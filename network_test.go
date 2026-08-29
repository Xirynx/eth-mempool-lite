package main

import "testing"

func TestSupportedNetworks(t *testing.T) {
	for _, name := range []string{"mainnet", "sepolia", "holesky", "hoodi"} {
		spec, err := lookupNetwork(name)
		if err != nil {
			t.Fatalf("lookupNetwork(%q): %v", name, err)
		}
		if spec.NetworkID == 0 || spec.Genesis == ([32]byte{}) || spec.Config == nil {
			t.Fatalf("network %q has incomplete configuration", name)
		}
	}
}
