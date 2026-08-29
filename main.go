package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	gethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/p2p"
)

const (
	programName    = "eth-mempool-lite"
	programVersion = "0.1.0"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

type options struct {
	network            string
	peers              int
	dialRatio          int
	datadir            string
	listen             string
	seenCache          int
	requestCache       int
	includeRaw         bool
	noDiscovery        bool
	noDefaultBootnodes bool
	bootnodes          stringList
	staticPeers        stringList
	statsInterval      time.Duration
	showVersion        bool
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", programName, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer, stderr io.Writer) error {
	opts, err := parseOptions(args, stderr)
	if err != nil {
		return err
	}
	if opts.showVersion {
		fmt.Fprintf(stdout, "%s %s (go-ethereum v1.17.5)\n", programName, programVersion)
		return nil
	}

	network, err := lookupNetwork(opts.network)
	if err != nil {
		return err
	}
	if opts.peers <= 0 || opts.peers > 200 {
		return fmt.Errorf("--peers must be between 1 and 200")
	}
	if opts.dialRatio <= 0 || opts.dialRatio > 100 {
		return fmt.Errorf("--dial-ratio must be between 1 and 100")
	}
	if opts.seenCache <= 0 {
		return fmt.Errorf("--seen-cache must be positive")
	}
	if opts.requestCache <= 0 {
		return fmt.Errorf("--request-cache must be positive")
	}
	if opts.noDiscovery && len(opts.staticPeers) == 0 {
		return errors.New("--no-discovery requires at least one --static-peer")
	}

	if err := os.MkdirAll(opts.datadir, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	key, err := loadOrCreateNodeKey(filepath.Join(opts.datadir, "nodekey"))
	if err != nil {
		return err
	}

	bootnodeURLs := append([]string(nil), opts.bootnodes...)
	if !opts.noDefaultBootnodes {
		bootnodeURLs = append(network.Bootnodes, bootnodeURLs...)
	}
	bootnodes, err := parseNodes(bootnodeURLs)
	if err != nil {
		return fmt.Errorf("bootnodes: %w", err)
	}
	staticPeers, err := parseNodes(opts.staticPeers)
	if err != nil {
		return fmt.Errorf("static peers: %w", err)
	}
	if !opts.noDiscovery && len(bootnodes) == 0 {
		return errors.New("discovery is enabled but no bootnodes are configured")
	}

	logger := log.New(stderr, programName+": ", log.LstdFlags|log.Lmicroseconds|log.LUTC)
	client := newMempoolClient(
		network,
		opts.seenCache,
		opts.requestCache,
		opts.includeRaw,
		stdout,
		logger,
	)

	server := &p2p.Server{Config: p2p.Config{
		PrivateKey:     key,
		MaxPeers:       opts.peers,
		DialRatio:      opts.dialRatio,
		NoDiscovery:    opts.noDiscovery,
		DiscoveryV4:    !opts.noDiscovery,
		DiscoveryV5:    false,
		Name:           fmt.Sprintf("%s/v%s", programName, programVersion),
		BootstrapNodes: bootnodes,
		StaticNodes:    staticPeers,
		NodeDatabase:   filepath.Join(opts.datadir, "nodes"),
		Protocols:      client.Protocols(),
		ListenAddr:     opts.listen,
	}}
	if err := server.Start(); err != nil {
		return fmt.Errorf("start p2p server: %w", err)
	}
	defer server.Stop()

	forkID := client.forks.localID()
	logger.Printf(
		"started network=%s network_id=%d protocols=eth/72,71,70,69 max_peers=%d fork_hash=%x fork_next=%d self=%s",
		network.Name, network.NetworkID, opts.peers, forkID.Hash, forkID.Next, server.Self(),
	)
	logger.Printf("stdout is JSONL; informational logs are on stderr")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var ticker *time.Ticker
	var stats <-chan time.Time
	if opts.statsInterval > 0 {
		ticker = time.NewTicker(opts.statsInterval)
		defer ticker.Stop()
		stats = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			logger.Printf("stopping: %v", ctx.Err())
			return nil
		case err := <-client.Fatal():
			return err
		case <-stats:
			logger.Printf("stats peers=%d unique_transactions=%d", client.PeerCount(), client.SeenCount())
		}
	}
}

func parseOptions(args []string, stderr io.Writer) (*options, error) {
	fs := flag.NewFlagSet(programName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	opts := &options{}
	fs.StringVar(&opts.network, "network", "mainnet", "Ethereum network: mainnet, sepolia, holesky, or hoodi")
	fs.IntVar(&opts.peers, "peers", 8, "maximum simultaneous execution-layer peers")
	fs.IntVar(&opts.dialRatio, "dial-ratio", 1, "outbound slot ratio; 1 makes every slot outbound, 2 makes about half outbound")
	fs.StringVar(&opts.datadir, "datadir", defaultDataDir(), "directory for the node key and discovery cache")
	fs.StringVar(&opts.listen, "listen", "0.0.0.0:0", "TCP/discv4 listen address; port 0 chooses an ephemeral port")
	fs.IntVar(&opts.seenCache, "seen-cache", 100000, "number of emitted transaction hashes retained for deduplication")
	fs.IntVar(&opts.requestCache, "request-cache", 20000, "per-peer announced hashes retained to avoid duplicate requests")
	fs.BoolVar(&opts.includeRaw, "include-raw", false, "include canonical raw transaction bytes in each JSON object")
	fs.BoolVar(&opts.noDiscovery, "no-discovery", false, "disable discv4; requires one or more --static-peer flags")
	fs.BoolVar(&opts.noDefaultBootnodes, "no-default-bootnodes", false, "do not use go-ethereum's built-in bootnodes")
	fs.Var(&opts.bootnodes, "bootnode", "additional enode:// or enr: bootstrap node (repeatable)")
	fs.Var(&opts.staticPeers, "static-peer", "static enode:// or enr: peer to maintain (repeatable)")
	fs.DurationVar(&opts.statsInterval, "stats-interval", 30*time.Second, "stderr statistics interval; 0 disables")
	fs.BoolVar(&opts.showVersion, "version", false, "print version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s [options] > mempool.jsonl\n\n", programName)
		fmt.Fprintln(stderr, "A chainless Ethereum execution-layer peer that discovers nodes and streams full")
		fmt.Fprint(stderr, "transactions observed through eth/69-72 transaction gossip. It does not sync blocks or state.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	return opts, nil
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".eth-mempool-lite"
	}
	return filepath.Join(home, ".eth-mempool-lite")
}

func loadOrCreateNodeKey(path string) (*ecdsa.PrivateKey, error) {
	if _, err := os.Stat(path); err == nil {
		key, err := gethcrypto.LoadECDSA(path)
		if err != nil {
			return nil, fmt.Errorf("load node key %s: %w", path, err)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat node key %s: %w", path, err)
	}
	key, err := gethcrypto.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("generate node key: %w", err)
	}
	temporary := path + ".tmp"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove stale temporary node key: %w", err)
	}
	if err := gethcrypto.SaveECDSA(temporary, key); err != nil {
		return nil, fmt.Errorf("save temporary node key: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return nil, fmt.Errorf("install node key: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("chmod node key: %w", err)
	}
	return key, nil
}
