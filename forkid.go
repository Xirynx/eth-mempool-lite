package main

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math/big"
	"reflect"
	"sort"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/forkid"
	"github.com/ethereum/go-ethereum/params"
)

// forkSchedule contains the EIP-2124 checksum progression for a configured
// chain. It mirrors go-ethereum's fork-id calculation, but starts from a known
// genesis hash so it does not need to instantiate the genesis state/block.
type forkSchedule struct {
	genesisTime uint64
	forks       []uint64
	sums        [][4]byte
}

func newForkSchedule(config *params.ChainConfig, genesis common.Hash, genesisTime uint64) *forkSchedule {
	blocks, times := gatherForks(config, genesisTime)
	forks := make([]uint64, 0, len(blocks)+len(times))
	forks = append(forks, blocks...)
	forks = append(forks, times...)

	sums := make([][4]byte, len(forks)+1)
	checksum := crc32.ChecksumIEEE(genesis.Bytes())
	sums[0] = checksumBytes(checksum)
	for i, fork := range forks {
		checksum = checksumUpdate(checksum, fork)
		sums[i+1] = checksumBytes(checksum)
	}
	return &forkSchedule{genesisTime: genesisTime, forks: forks, sums: sums}
}

// localID is the EIP-2124 identity of an unsynced node at genesis. This is a
// legitimate syncing posture: current peers with a checksum that is a known
// superset are accepted by validateRemote.
func (s *forkSchedule) localID() forkid.ID {
	var next uint64
	if len(s.forks) != 0 {
		next = s.forks[0]
	}
	return forkid.ID{Hash: s.sums[0], Next: next}
}

// validateRemote applies the EIP-2124 rules from the perspective of a local
// node whose head is block 0 at the network's genesis timestamp.
func (s *forkSchedule) validateRemote(id forkid.ID) error {
	if id.Hash == s.sums[0] {
		// Same current fork state. Reject only if the remote claims an unknown
		// next fork that has already passed our genesis-time posture.
		const timestampThreshold = uint64(1438269973)
		if id.Next > timestampThreshold && s.genesisTime >= id.Next {
			return fmt.Errorf("remote fork %x announces already-passed timestamp %d", id.Hash, id.Next)
		}
		return nil
	}
	// Any later checksum in our configured progression is a valid superset.
	// This is EIP-2124 rule 3 and is what lets a block-zero observer connect
	// to fully-synced peers without lying about having chain history.
	for i := 1; i < len(s.sums); i++ {
		if id.Hash == s.sums[i] {
			return nil
		}
	}
	return fmt.Errorf("fork checksum %x is not in the configured chain progression", id.Hash)
}

func checksumUpdate(checksum uint32, fork uint64) uint32 {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], fork)
	return crc32.Update(checksum, crc32.IEEETable, encoded[:])
}

func checksumBytes(checksum uint32) [4]byte {
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], checksum)
	return out
}

// gatherForks follows go-ethereum/core/forkid.gatherForks. Forks at block zero
// and timestamp forks at/before genesis are part of the genesis ruleset and are
// not appended to the checksum progression.
func gatherForks(config *params.ChainConfig, genesisTime uint64) ([]uint64, []uint64) {
	kind := reflect.TypeOf(params.ChainConfig{})
	conf := reflect.ValueOf(config).Elem()
	uint64Pointer := reflect.TypeOf((*uint64)(nil))
	bigIntPointer := reflect.TypeOf((*big.Int)(nil))

	var byBlock []uint64
	var byTime []uint64
	for i := 0; i < kind.NumField(); i++ {
		field := kind.Field(i)
		isTime := strings.HasSuffix(field.Name, "Time")
		if !isTime && !strings.HasSuffix(field.Name, "Block") {
			continue
		}
		switch field.Type {
		case uint64Pointer:
			if rule := conf.Field(i).Interface().(*uint64); rule != nil {
				byTime = append(byTime, *rule)
			}
		case bigIntPointer:
			if rule := conf.Field(i).Interface().(*big.Int); rule != nil {
				byBlock = append(byBlock, rule.Uint64())
			}
		}
	}
	sort.Slice(byBlock, func(i, j int) bool { return byBlock[i] < byBlock[j] })
	sort.Slice(byTime, func(i, j int) bool { return byTime[i] < byTime[j] })
	byBlock = dedupeUint64s(byBlock)
	byTime = dedupeUint64s(byTime)

	if len(byBlock) > 0 && byBlock[0] == 0 {
		byBlock = byBlock[1:]
	}
	for len(byTime) > 0 && byTime[0] <= genesisTime {
		byTime = byTime[1:]
	}
	return byBlock, byTime
}

func dedupeUint64s(values []uint64) []uint64 {
	if len(values) < 2 {
		return values
	}
	out := values[:1]
	for _, value := range values[1:] {
		if value != out[len(out)-1] {
			out = append(out, value)
		}
	}
	return out
}
