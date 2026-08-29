package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/forkid"
	"github.com/ethereum/go-ethereum/core/types"
	eth "github.com/ethereum/go-ethereum/eth/protocols/eth"
	"github.com/ethereum/go-ethereum/p2p"
	"github.com/ethereum/go-ethereum/p2p/enr"
	"github.com/ethereum/go-ethereum/rlp"
)

const (
	maxMessageSize           = 10 * 1024 * 1024
	maxTransactionsPerMsg    = 5000
	maxAnnouncementsPerMsg   = 5000
	maxHashesPerRequest      = 256
	maxPendingPooledRequests = 64
	maxChainRequestItems     = 1024
	handshakeTimeout         = 5 * time.Second
)

var protocolLengths = map[uint]uint64{
	eth.ETH69: 18,
	eth.ETH70: 18,
	eth.ETH71: 20,
	eth.ETH72: 22,
}

// ethENREntry advertises our EIP-2124 fork identity in the local node record.
// Its RLP shape and ENR key match the execution-layer "eth" entry.
type ethENREntry struct {
	ForkID forkid.ID
	Rest   []rlp.RawValue `rlp:"tail"`
}

func (*ethENREntry) ENRKey() string { return "eth" }

var _ enr.Entry = (*ethENREntry)(nil)

type pendingPooledRequest struct {
	order []common.Hash
	index map[common.Hash]int
}

type peerState struct {
	requested *hashCache
	pending   map[uint64]pendingPooledRequest
	context   peerContext
}

type mempoolClient struct {
	network      *networkSpec
	forks        *forkSchedule
	seen         *hashCache
	requestCache int
	includeRaw   bool
	output       *jsonlWriter
	logger       *log.Logger

	nextRequestID atomic.Uint64
	peerCount     atomic.Int64
	fatalOnce     sync.Once
	fatal         chan error
}

func newMempoolClient(
	network *networkSpec,
	seenCache int,
	requestCache int,
	includeRaw bool,
	output io.Writer,
	logger *log.Logger,
) *mempoolClient {
	client := &mempoolClient{
		network:      network,
		forks:        newForkSchedule(network.Config, network.Genesis, network.GenesisTime),
		seen:         newHashCache(seenCache),
		requestCache: requestCache,
		includeRaw:   includeRaw,
		output:       newJSONLWriter(output),
		logger:       logger,
		fatal:        make(chan error, 1),
	}
	client.nextRequestID.Store(uint64(time.Now().UnixNano()))
	return client
}

func (c *mempoolClient) Protocols() []p2p.Protocol {
	versions := []uint{eth.ETH72, eth.ETH71, eth.ETH70, eth.ETH69}
	protocols := make([]p2p.Protocol, 0, len(versions))
	for _, version := range versions {
		version := version
		protocols = append(protocols, p2p.Protocol{
			Name:    eth.ProtocolName,
			Version: version,
			Length:  protocolLengths[version],
			Run: func(peer *p2p.Peer, rw p2p.MsgReadWriter) error {
				return c.runPeer(version, peer, rw)
			},
			NodeInfo: func() interface{} {
				return map[string]interface{}{
					"network": c.network.NetworkID,
					"genesis": c.network.Genesis,
					"head":    c.network.Genesis,
				}
			},
			Attributes: []enr.Entry{
				&ethENREntry{ForkID: c.forks.localID()},
			},
		})
	}
	return protocols
}

func (c *mempoolClient) Fatal() <-chan error { return c.fatal }

func (c *mempoolClient) PeerCount() int64 { return c.peerCount.Load() }

func (c *mempoolClient) SeenCount() int { return c.seen.Len() }

func (c *mempoolClient) fail(err error) {
	if err == nil {
		return
	}
	c.fatalOnce.Do(func() { c.fatal <- err })
}

func (c *mempoolClient) runPeer(version uint, peer *p2p.Peer, rw p2p.MsgReadWriter) (runErr error) {
	status, err := c.handshake(version, rw)
	if err != nil {
		return err
	}
	id := peer.ID()
	peerID := hex.EncodeToString(id[:])
	remote := ""
	if peer.RemoteAddr() != nil {
		remote = peer.RemoteAddr().String()
	}
	state := &peerState{
		requested: newHashCache(c.requestCache),
		pending:   make(map[uint64]pendingPooledRequest),
		context: peerContext{
			ID:          peerID,
			Name:        peer.Fullname(),
			Remote:      remote,
			Inbound:     peer.Inbound(),
			Protocol:    fmt.Sprintf("eth/%d", version),
			LatestBlock: status.LatestBlock,
		},
	}

	c.peerCount.Add(1)
	c.logger.Printf(
		"peer connected id=%s protocol=eth/%d client=%q remote=%s head=%d node=%s",
		shortID(peerID), version, peer.Fullname(), remote, status.LatestBlock, peer.Node().URLv4(),
	)
	defer func() {
		c.peerCount.Add(-1)
		c.logger.Printf(
			"peer disconnected id=%s protocol=eth/%d remote=%s error=%v",
			shortID(peerID), version, remote, runErr,
		)
	}()

	for {
		msg, err := rw.ReadMsg()
		if err != nil {
			return err
		}
		if msg.Size > maxMessageSize {
			_ = msg.Discard()
			return fmt.Errorf("message %#x too large: %d > %d", msg.Code, msg.Size, maxMessageSize)
		}
		handleErr := c.handleMessage(version, state, rw, msg)
		discardErr := msg.Discard()
		if handleErr != nil {
			return handleErr
		}
		if discardErr != nil {
			return fmt.Errorf("discard message %#x payload: %w", msg.Code, discardErr)
		}
	}
}

func (c *mempoolClient) handshake(version uint, rw p2p.MsgReadWriter) (*eth.StatusPacket, error) {
	local := &eth.StatusPacket{
		ProtocolVersion: uint32(version),
		NetworkID:       c.network.NetworkID,
		Genesis:         c.network.Genesis,
		ForkID:          c.forks.localID(),
		EarliestBlock:   0,
		LatestBlock:     0,
		LatestBlockHash: c.network.Genesis,
	}

	var remote eth.StatusPacket
	errCh := make(chan error, 2)
	go func() { errCh <- p2p.Send(rw, eth.StatusMsg, local) }()
	go func() { errCh <- c.readStatus(version, rw, &remote) }()

	timer := time.NewTimer(handshakeTimeout)
	defer timer.Stop()
	for i := 0; i < 2; i++ {
		select {
		case err := <-errCh:
			if err != nil {
				return nil, err
			}
		case <-timer.C:
			return nil, p2p.DiscReadTimeout
		}
	}
	return &remote, nil
}

func (c *mempoolClient) readStatus(version uint, rw p2p.MsgReadWriter, remote *eth.StatusPacket) error {
	msg, err := rw.ReadMsg()
	if err != nil {
		return err
	}
	defer msg.Discard()
	if msg.Code != eth.StatusMsg {
		return fmt.Errorf("first eth message has code %#x, want status %#x", msg.Code, eth.StatusMsg)
	}
	if msg.Size > maxMessageSize {
		return fmt.Errorf("status message too large: %d", msg.Size)
	}
	if err := msg.Decode(remote); err != nil {
		return fmt.Errorf("decode status: %w", err)
	}
	if remote.ProtocolVersion != uint32(version) {
		return fmt.Errorf("protocol mismatch: remote eth/%d, negotiated eth/%d", remote.ProtocolVersion, version)
	}
	if remote.NetworkID != c.network.NetworkID {
		return fmt.Errorf("network mismatch: remote %d, local %d", remote.NetworkID, c.network.NetworkID)
	}
	if remote.Genesis != c.network.Genesis {
		return fmt.Errorf("genesis mismatch: remote %s, local %s", remote.Genesis, c.network.Genesis)
	}
	if err := c.forks.validateRemote(remote.ForkID); err != nil {
		return fmt.Errorf("fork-id rejected: %w", err)
	}
	if remote.EarliestBlock > remote.LatestBlock {
		return fmt.Errorf("invalid remote block range: earliest %d > latest %d", remote.EarliestBlock, remote.LatestBlock)
	}
	if remote.LatestBlockHash == (common.Hash{}) {
		return errors.New("invalid remote block range: zero latest hash")
	}
	return nil
}

func (c *mempoolClient) handleMessage(
	version uint,
	state *peerState,
	rw p2p.MsgReadWriter,
	msg p2p.Msg,
) error {
	switch msg.Code {
	case eth.StatusMsg:
		return errors.New("unexpected second status message")

	case eth.TransactionsMsg:
		var packet eth.TransactionsPacket
		if err := msg.Decode(&packet); err != nil {
			return fmt.Errorf("decode Transactions: %w", err)
		}
		if packet.Len() > maxTransactionsPerMsg {
			return fmt.Errorf("Transactions contains %d transactions (limit %d)", packet.Len(), maxTransactionsPerMsg)
		}
		transactions, err := packet.Items()
		if err != nil {
			return fmt.Errorf("decode Transactions items: %w", err)
		}
		return c.emitTransactions(state.context, "broadcast", msg.Time(), transactions)

	case eth.NewPooledTransactionHashesMsg:
		var hashes []common.Hash
		if version >= eth.ETH72 {
			var packet eth.NewPooledTransactionHashesPacket72
			if err := msg.Decode(&packet); err != nil {
				return fmt.Errorf("decode NewPooledTransactionHashes/72: %w", err)
			}
			if len(packet.Hashes) != len(packet.Types) || len(packet.Hashes) != len(packet.Sizes) {
				return fmt.Errorf(
					"NewPooledTransactionHashes field lengths differ: hashes=%d types=%d sizes=%d",
					len(packet.Hashes), len(packet.Types), len(packet.Sizes),
				)
			}
			hashes = packet.Hashes
		} else {
			var packet eth.NewPooledTransactionHashesPacket71
			if err := msg.Decode(&packet); err != nil {
				return fmt.Errorf("decode NewPooledTransactionHashes/71: %w", err)
			}
			if len(packet.Hashes) != len(packet.Types) || len(packet.Hashes) != len(packet.Sizes) {
				return fmt.Errorf(
					"NewPooledTransactionHashes field lengths differ: hashes=%d types=%d sizes=%d",
					len(packet.Hashes), len(packet.Types), len(packet.Sizes),
				)
			}
			hashes = packet.Hashes
		}
		if len(hashes) > maxAnnouncementsPerMsg {
			return fmt.Errorf("NewPooledTransactionHashes contains %d hashes (limit %d)", len(hashes), maxAnnouncementsPerMsg)
		}
		return c.requestUnknownTransactions(state, rw, hashes)

	case eth.GetPooledTransactionsMsg:
		var request eth.GetPooledTransactionsPacket
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetPooledTransactions: %w", err)
		}
		if len(request.GetPooledTransactionsRequest) > maxHashesPerRequest {
			return fmt.Errorf("GetPooledTransactions contains %d hashes (limit %d)", len(request.GetPooledTransactionsRequest), maxHashesPerRequest)
		}
		return p2p.Send(rw, eth.PooledTransactionsMsg, &eth.PooledTransactionsPacket{RequestId: request.RequestId})

	case eth.PooledTransactionsMsg:
		var packet eth.PooledTransactionsPacket
		if err := msg.Decode(&packet); err != nil {
			return fmt.Errorf("decode PooledTransactions: %w", err)
		}
		expected, ok := state.pending[packet.RequestId]
		if !ok {
			return fmt.Errorf("unsolicited PooledTransactions response id=%d", packet.RequestId)
		}
		delete(state.pending, packet.RequestId)
		if packet.List.Len() > len(expected.order) {
			return fmt.Errorf(
				"PooledTransactions contains %d transactions for %d requested hashes",
				packet.List.Len(), len(expected.order),
			)
		}
		transactions, err := packet.List.Items()
		if err != nil {
			return fmt.Errorf("decode PooledTransactions items: %w", err)
		}
		lastPosition := -1
		for _, tx := range transactions {
			if tx == nil {
				return errors.New("PooledTransactions contains a nil transaction")
			}
			hash := tx.Hash()
			position, ok := expected.index[hash]
			if !ok {
				return fmt.Errorf("PooledTransactions contains unrequested transaction %s", hash)
			}
			if position <= lastPosition {
				return fmt.Errorf("PooledTransactions repeats or reorders transaction %s", hash)
			}
			lastPosition = position
		}
		if err := c.emitTransactions(state.context, "pooled_response", msg.Time(), transactions); err != nil {
			return err
		}
		// A response may stop at its soft byte limit. Per the eth protocol,
		// hashes after the last returned transaction should be requested again;
		// gaps before it are treated as unavailable from this peer.
		if len(transactions) > 0 && lastPosition+1 < len(expected.order) {
			tail := append([]common.Hash(nil), expected.order[lastPosition+1:]...)
			return c.sendPooledRequest(state, rw, tail)
		}
		return nil

	case eth.GetBlockHeadersMsg:
		var request eth.GetBlockHeadersPacket
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetBlockHeaders: %w", err)
		}
		if request.GetBlockHeadersRequest == nil {
			return errors.New("GetBlockHeaders has no request body")
		}
		if request.Amount > maxChainRequestItems {
			return fmt.Errorf("GetBlockHeaders amount %d exceeds limit %d", request.Amount, maxChainRequestItems)
		}
		return p2p.Send(rw, eth.BlockHeadersMsg, &eth.BlockHeadersPacket{RequestId: request.RequestId})

	case eth.GetBlockBodiesMsg:
		var request eth.GetBlockBodiesPacket
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetBlockBodies: %w", err)
		}
		if len(request.GetBlockBodiesRequest) > maxChainRequestItems {
			return fmt.Errorf(
				"GetBlockBodies contains %d hashes (limit %d)",
				len(request.GetBlockBodiesRequest), maxChainRequestItems,
			)
		}
		return p2p.Send(rw, eth.BlockBodiesMsg, &eth.BlockBodiesPacket{RequestId: request.RequestId})

	case eth.GetReceiptsMsg:
		if version == eth.ETH69 {
			var request eth.GetReceiptsPacket69
			if err := msg.Decode(&request); err != nil {
				return fmt.Errorf("decode GetReceipts/69: %w", err)
			}
			if len(request.GetReceiptsRequest) > maxChainRequestItems {
				return fmt.Errorf(
					"GetReceipts contains %d hashes (limit %d)",
					len(request.GetReceiptsRequest), maxChainRequestItems,
				)
			}
			return p2p.Send(rw, eth.ReceiptsMsg, &eth.ReceiptsPacket69{RequestId: request.RequestId})
		}
		var request eth.GetReceiptsPacket70
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetReceipts/70+: %w", err)
		}
		if len(request.GetReceiptsRequest) > maxChainRequestItems {
			return fmt.Errorf(
				"GetReceipts contains %d hashes (limit %d)",
				len(request.GetReceiptsRequest), maxChainRequestItems,
			)
		}
		return p2p.Send(rw, eth.ReceiptsMsg, &eth.ReceiptsPacket70{RequestId: request.RequestId})

	case eth.GetBlockAccessListsMsg:
		if version < eth.ETH71 {
			return fmt.Errorf("BlockAccessLists request is invalid on eth/%d", version)
		}
		var request eth.GetBlockAccessListsPacket
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetBlockAccessLists: %w", err)
		}
		if len(request.GetBlockAccessListsRequest) > maxChainRequestItems {
			return fmt.Errorf(
				"GetBlockAccessLists contains %d hashes (limit %d)",
				len(request.GetBlockAccessListsRequest), maxChainRequestItems,
			)
		}
		var list rlp.RawList[rlp.RawValue]
		for range request.GetBlockAccessListsRequest {
			if err := list.AppendRaw(rlp.EmptyString); err != nil {
				return fmt.Errorf("build empty BlockAccessLists response: %w", err)
			}
		}
		return p2p.Send(rw, eth.BlockAccessListsMsg, &eth.BlockAccessListPacket{
			RequestId: request.RequestId,
			List:      list,
		})

	case eth.GetCellsMsg:
		if version < eth.ETH72 {
			return fmt.Errorf("Cells request is invalid on eth/%d", version)
		}
		var request eth.GetCellsRequestPacket
		if err := msg.Decode(&request); err != nil {
			return fmt.Errorf("decode GetCells: %w", err)
		}
		if len(request.Hashes) > maxChainRequestItems {
			return fmt.Errorf(
				"GetCells contains %d hashes (limit %d)",
				len(request.Hashes), maxChainRequestItems,
			)
		}
		return p2p.Send(rw, eth.CellsMsg, &eth.CellsPacket{
			RequestId: request.RequestId,
			CellsResponse: eth.CellsResponse{
				Mask: request.Mask,
			},
		})

	case eth.BlockRangeUpdateMsg:
		var update eth.BlockRangeUpdatePacket
		if err := msg.Decode(&update); err != nil {
			return fmt.Errorf("decode BlockRangeUpdate: %w", err)
		}
		if update.EarliestBlock > update.LatestBlock {
			return fmt.Errorf("invalid BlockRangeUpdate: earliest %d > latest %d", update.EarliestBlock, update.LatestBlock)
		}
		if update.LatestBlockHash == (common.Hash{}) {
			return errors.New("invalid BlockRangeUpdate: zero latest hash")
		}
		state.context.LatestBlock = update.LatestBlock
		return nil

	case eth.NewBlockHashesMsg, eth.NewBlockMsg,
		eth.BlockHeadersMsg, eth.BlockBodiesMsg, eth.ReceiptsMsg,
		eth.BlockAccessListsMsg, eth.CellsMsg:
		// We do not maintain chain state or issue these request types. Fully
		// consuming the frame is enough to remain a well-behaved peer.
		return nil

	default:
		return fmt.Errorf("invalid eth/%d message code %#x", version, msg.Code)
	}
}

func (c *mempoolClient) requestUnknownTransactions(
	state *peerState,
	rw p2p.MsgReadWriter,
	hashes []common.Hash,
) error {
	unknown := make([]common.Hash, 0, len(hashes))
	for _, hash := range hashes {
		if hash == (common.Hash{}) || c.seen.Contains(hash) {
			continue
		}
		if state.requested.Add(hash) {
			unknown = append(unknown, hash)
		}
	}
	for len(unknown) > 0 {
		batchSize := maxHashesPerRequest
		if len(unknown) < batchSize {
			batchSize = len(unknown)
		}
		batch := append([]common.Hash(nil), unknown[:batchSize]...)
		unknown = unknown[batchSize:]
		if err := c.sendPooledRequest(state, rw, batch); err != nil {
			return err
		}
	}
	return nil
}

func (c *mempoolClient) sendPooledRequest(
	state *peerState,
	rw p2p.MsgReadWriter,
	hashes []common.Hash,
) error {
	if len(hashes) == 0 {
		return nil
	}
	if len(hashes) > maxHashesPerRequest {
		return fmt.Errorf("internal pooled request has %d hashes (limit %d)", len(hashes), maxHashesPerRequest)
	}
	if len(state.pending) >= maxPendingPooledRequests {
		return fmt.Errorf(
			"peer has %d pooled-transaction requests in flight (limit %d)",
			len(state.pending), maxPendingPooledRequests,
		)
	}
	batch := append([]common.Hash(nil), hashes...)
	requestID := c.nextRequestID.Add(1)
	expected := pendingPooledRequest{
		order: batch,
		index: make(map[common.Hash]int, len(batch)),
	}
	for position, hash := range batch {
		expected.index[hash] = position
	}
	state.pending[requestID] = expected
	if err := p2p.Send(rw, eth.GetPooledTransactionsMsg, &eth.GetPooledTransactionsPacket{
		RequestId:                    requestID,
		GetPooledTransactionsRequest: batch,
	}); err != nil {
		delete(state.pending, requestID)
		return fmt.Errorf("request pooled transactions: %w", err)
	}
	return nil
}

func (c *mempoolClient) emitTransactions(
	peer peerContext,
	source string,
	seenAt time.Time,
	transactions []*types.Transaction,
) error {
	for _, tx := range transactions {
		if tx == nil {
			return errors.New("received nil transaction")
		}
		if !c.seen.Add(tx.Hash()) {
			continue
		}
		event, err := makeTransactionEvent(tx, peer, source, seenAt, c.includeRaw)
		if err != nil {
			return err
		}
		if err := c.output.Write(event); err != nil {
			fatal := fmt.Errorf("write JSONL output: %w", err)
			c.fail(fatal)
			return fatal
		}
	}
	return nil
}

func shortID(id string) string {
	if len(id) <= 16 {
		return id
	}
	return id[:16]
}
