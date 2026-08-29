package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
)

type peerContext struct {
	ID          string
	Name        string
	Remote      string
	Inbound     bool
	Protocol    string
	LatestBlock uint64
}

type transactionEvent struct {
	SeenAt               time.Time `json:"seen_at"`
	PeerID               string    `json:"peer_id"`
	PeerName             string    `json:"peer_name"`
	Remote               string    `json:"remote"`
	Inbound              bool      `json:"inbound"`
	Protocol             string    `json:"protocol"`
	PeerLatestBlock      uint64    `json:"peer_latest_block"`
	Source               string    `json:"source"`
	Hash                 string    `json:"hash"`
	Type                 uint8     `json:"type"`
	From                 *string   `json:"from"`
	SenderError          string    `json:"sender_error,omitempty"`
	To                   *string   `json:"to"`
	Nonce                uint64    `json:"nonce"`
	Gas                  uint64    `json:"gas"`
	Value                string    `json:"value"`
	ChainID              string    `json:"chain_id"`
	GasPrice             string    `json:"gas_price"`
	MaxFeePerGas         string    `json:"max_fee_per_gas,omitempty"`
	MaxPriorityFeePerGas string    `json:"max_priority_fee_per_gas,omitempty"`
	MaxFeePerBlobGas     string    `json:"max_fee_per_blob_gas,omitempty"`
	BlobVersionedHashes  []string  `json:"blob_versioned_hashes,omitempty"`
	Input                string    `json:"input"`
	InputSize            int       `json:"input_size"`
	CanonicalEncodedSize int       `json:"canonical_encoded_size"`
	RawTransaction       string    `json:"raw_tx,omitempty"`
}

type jsonlWriter struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func newJSONLWriter(w io.Writer) *jsonlWriter {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return &jsonlWriter{encoder: encoder}
}

func (w *jsonlWriter) Write(event *transactionEvent) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.encoder.Encode(event)
}

func makeTransactionEvent(
	tx *types.Transaction,
	peer peerContext,
	source string,
	seenAt time.Time,
	includeRaw bool,
) (*transactionEvent, error) {
	if seenAt.IsZero() {
		seenAt = time.Now()
	}
	canonical := tx.WithoutBlobTxSidecar()
	encoded, err := canonical.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("encode transaction %s: %w", tx.Hash(), err)
	}

	var to *string
	if address := tx.To(); address != nil {
		value := address.Hex()
		to = &value
	}

	var from *string
	var senderError string
	// LatestSignerForChainID only rejects a nil chain ID: it panics on a zero one.
	// Unprotected pre-EIP-155 legacy transactions report chain ID 0, and a peer can
	// gossip a typed transaction carrying chain ID 0, so screen both out here.
	signer := types.Signer(types.HomesteadSigner{})
	if chainID := tx.ChainId(); tx.Protected() && chainID != nil && chainID.Sign() > 0 {
		signer = types.LatestSignerForChainID(chainID)
	}
	sender, err := types.Sender(signer, tx)
	if err == nil {
		value := sender.Hex()
		from = &value
	} else {
		senderError = err.Error()
	}

	event := &transactionEvent{
		SeenAt:               seenAt.UTC(),
		PeerID:               peer.ID,
		PeerName:             peer.Name,
		Remote:               peer.Remote,
		Inbound:              peer.Inbound,
		Protocol:             peer.Protocol,
		PeerLatestBlock:      peer.LatestBlock,
		Source:               source,
		Hash:                 tx.Hash().Hex(),
		Type:                 tx.Type(),
		From:                 from,
		SenderError:          senderError,
		To:                   to,
		Nonce:                tx.Nonce(),
		Gas:                  tx.Gas(),
		Value:                tx.Value().String(),
		ChainID:              tx.ChainId().String(),
		GasPrice:             tx.GasPrice().String(),
		Input:                hexutil.Encode(tx.Data()),
		InputSize:            len(tx.Data()),
		CanonicalEncodedSize: len(encoded),
	}
	if tx.Type() >= types.DynamicFeeTxType {
		event.MaxFeePerGas = tx.GasFeeCap().String()
		event.MaxPriorityFeePerGas = tx.GasTipCap().String()
	}
	if tx.Type() == types.BlobTxType {
		event.MaxFeePerBlobGas = tx.BlobGasFeeCap().String()
		for _, hash := range tx.BlobHashes() {
			event.BlobVersionedHashes = append(event.BlobVersionedHashes, hash.Hex())
		}
	}
	if includeRaw {
		event.RawTransaction = hexutil.Encode(encoded)
	}
	return event, nil
}
