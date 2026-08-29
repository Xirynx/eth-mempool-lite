package main

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/p2p/enode"
	"github.com/ethereum/go-ethereum/params"
)

type networkSpec struct {
	Name        string
	NetworkID   uint64
	Genesis     common.Hash
	GenesisTime uint64
	Config      *params.ChainConfig
	Bootnodes   []string
}

func lookupNetwork(name string) (*networkSpec, error) {
	var spec networkSpec
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mainnet", "main":
		spec = networkSpec{
			Name:        "mainnet",
			NetworkID:   params.MainnetChainConfig.ChainID.Uint64(),
			Genesis:     params.MainnetGenesisHash,
			GenesisTime: 0,
			Config:      params.MainnetChainConfig,
			Bootnodes:   append([]string(nil), params.MainnetBootnodes...),
		}
	case "sepolia":
		spec = networkSpec{
			Name:        "sepolia",
			NetworkID:   params.SepoliaChainConfig.ChainID.Uint64(),
			Genesis:     params.SepoliaGenesisHash,
			GenesisTime: 1633267481,
			Config:      params.SepoliaChainConfig,
			Bootnodes:   append([]string(nil), params.SepoliaBootnodes...),
		}
	case "holesky":
		spec = networkSpec{
			Name:        "holesky",
			NetworkID:   params.HoleskyChainConfig.ChainID.Uint64(),
			Genesis:     params.HoleskyGenesisHash,
			GenesisTime: 1695902100,
			Config:      params.HoleskyChainConfig,
			Bootnodes:   append([]string(nil), params.HoleskyBootnodes...),
		}
	case "hoodi":
		spec = networkSpec{
			Name:        "hoodi",
			NetworkID:   params.HoodiChainConfig.ChainID.Uint64(),
			Genesis:     params.HoodiGenesisHash,
			GenesisTime: 1742212800,
			Config:      params.HoodiChainConfig,
			Bootnodes:   append([]string(nil), params.HoodiBootnodes...),
		}
	default:
		return nil, fmt.Errorf("unknown network %q (supported: mainnet, sepolia, holesky, hoodi)", name)
	}
	return &spec, nil
}

func parseNodes(values []string) ([]*enode.Node, error) {
	seen := make(map[enode.ID]struct{}, len(values))
	nodes := make([]*enode.Node, 0, len(values))
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		node, err := enode.Parse(enode.ValidSchemes, raw)
		if err != nil {
			return nil, fmt.Errorf("parse node %q: %w", raw, err)
		}
		if _, ok := seen[node.ID()]; ok {
			continue
		}
		seen[node.ID()] = struct{}{}
		nodes = append(nodes, node)
	}
	return nodes, nil
}
