package main

import (
	"testing"

	"github.com/ethereum/go-ethereum/core/forkid"
)

func TestMainnetGenesisForkID(t *testing.T) {
	network, err := lookupNetwork("mainnet")
	if err != nil {
		t.Fatal(err)
	}
	schedule := newForkSchedule(network.Config, network.Genesis, network.GenesisTime)
	got := schedule.localID()
	wantHash := [4]byte{0xfc, 0x64, 0xec, 0x04}
	if got.Hash != wantHash {
		t.Fatalf("fork hash = %x, want %x", got.Hash, wantHash)
	}
	if got.Next != 1_150_000 {
		t.Fatalf("next fork = %d, want 1150000", got.Next)
	}
}

func TestForkScheduleAcceptsKnownSuperset(t *testing.T) {
	network, err := lookupNetwork("mainnet")
	if err != nil {
		t.Fatal(err)
	}
	schedule := newForkSchedule(network.Config, network.Genesis, network.GenesisTime)
	if len(schedule.sums) < 2 {
		t.Fatal("mainnet fork schedule unexpectedly has no post-genesis checksum")
	}
	remote := forkid.ID{Hash: schedule.sums[len(schedule.sums)-1]}
	if err := schedule.validateRemote(remote); err != nil {
		t.Fatalf("known remote fork superset was rejected: %v", err)
	}
}

func TestForkScheduleRejectsUnknownChecksum(t *testing.T) {
	network, err := lookupNetwork("mainnet")
	if err != nil {
		t.Fatal(err)
	}
	schedule := newForkSchedule(network.Config, network.Genesis, network.GenesisTime)
	remote := forkid.ID{Hash: [4]byte{0xde, 0xad, 0xbe, 0xef}}
	if err := schedule.validateRemote(remote); err == nil {
		t.Fatal("unknown remote fork checksum was accepted")
	}
}
