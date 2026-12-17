// Copyright 2026 WindPay. Modification of the go-ethereum library, GNU LGPL v3.

package types

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa44"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rlp"
)

var pqTestChainID = big.NewInt(5552077)

// pqSign builds a PQTx, lets mutate change it before signing, signs it with
// ctx and returns the transaction and the key's address.
func pqSign(t *testing.T, chainID *big.Int, ctx []byte, mutate func(*PQTx)) (*Transaction, common.Address) {
	t.Helper()
	pk, sk, err := mldsa44.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := pk.MarshalBinary()
	to := common.HexToAddress("0x00000000000000000000000000000000000c0FFe")
	inner := &PQTx{
		ChainID:   chainID,
		Nonce:     7,
		GasTipCap: big.NewInt(476190476191),
		GasFeeCap: big.NewInt(476190476191),
		Gas:       40000,
		To:        &to,
		Value:     big.NewInt(1e18),
		From:      PQAddress(PQAlgMLDSA44, pub),
		Alg:       PQAlgMLDSA44,
		PubKey:    pub,
	}
	if mutate != nil {
		mutate(inner)
	}
	h := NewTx(inner).inner.sigHash(chainID)
	sig := make([]byte, mldsa44.SignatureSize)
	if err := mldsa44.SignTo(sk, h[:], ctx, true, sig); err != nil {
		t.Fatal(err)
	}
	inner.Signature = sig
	return NewTx(inner), PQAddress(PQAlgMLDSA44, pub)
}

func pqSigner() Signer { return withPQ(NewLondonSigner(pqTestChainID)) }

func TestPQTxSenderValid(t *testing.T) {
	tx, addr := pqSign(t, pqTestChainID, PQTxContext, nil)
	from, err := Sender(pqSigner(), tx)
	if err != nil {
		t.Fatalf("valid tx rejected: %v", err)
	}
	if from != addr {
		t.Fatalf("sender %x, want %x", from, addr)
	}
	if got := tx.PQSigBytes(); got != 1312+2420 {
		t.Fatalf("PQSigBytes %d, want 3732", got)
	}
}

func TestPQTxRejectedBySignerWithoutFork(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	if _, err := Sender(NewLondonSigner(pqTestChainID), tx); !errors.Is(err, ErrTxTypeNotSupported) {
		t.Fatalf("signer without the fork: got %v, want ErrTxTypeNotSupported", err)
	}
}

func TestPQTxMakeSignerForkBlock(t *testing.T) {
	cfg := *params.TestChainConfig
	cfg.ChainID = pqTestChainID
	cfg.WindpayPQBlock = big.NewInt(10)
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	if _, err := Sender(MakeSigner(&cfg, big.NewInt(9), 0), tx); !errors.Is(err, ErrTxTypeNotSupported) {
		t.Fatalf("block 9 (before fork): got %v, want ErrTxTypeNotSupported", err)
	}
	if _, err := Sender(MakeSigner(&cfg, big.NewInt(10), 0), tx); err != nil {
		t.Fatalf("block 10 (fork): %v", err)
	}
	if _, err := Sender(LatestSigner(&cfg), tx); err != nil {
		t.Fatalf("LatestSigner with fork scheduled: %v", err)
	}
}

func TestPQTxTamperedFieldRejected(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	inner := tx.inner.copy().(*PQTx)
	inner.Value = big.NewInt(2e18) // change the amount after signing
	if _, err := Sender(pqSigner(), NewTx(inner)); !errors.Is(err, ErrPQBadSignature) {
		t.Fatalf("tampered value: got %v, want ErrPQBadSignature", err)
	}
}

func TestPQTxTamperedSignatureRejected(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	inner := tx.inner.copy().(*PQTx)
	inner.Signature[100] ^= 1
	if _, err := Sender(pqSigner(), NewTx(inner)); !errors.Is(err, ErrPQBadSignature) {
		t.Fatalf("flipped signature bit: got %v, want ErrPQBadSignature", err)
	}
}

func TestPQTxSignerDefersKeyRuleToState(t *testing.T) {
	// A valid signature with From set to another address. The signer only
	// proves the signature; whether this key may sign for From is decided by
	// core/pqkeys.CheckSender (tested there), because it needs the registry.
	victim := common.HexToAddress("0xF7482E361625c63e62eA573693CcfD7538Ae6AeB")
	tx, addr := pqSign(t, pqTestChainID, PQTxContext, func(p *PQTx) { p.From = victim })
	from, err := Sender(pqSigner(), tx)
	if err != nil || from != victim {
		t.Fatalf("signer: got %x %v, want the claimed from and no error", from, err)
	}
	h, ok := tx.PQKeyHash()
	if !ok || common.BytesToAddress(h[12:]) != addr {
		t.Fatal("PQKeyHash low 20 bytes must be the key's derived address")
	}
}

func TestPQTxWrongContextRejected(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, []byte("windpay-seal-v1"), nil)
	if _, err := Sender(pqSigner(), tx); !errors.Is(err, ErrPQBadSignature) {
		t.Fatalf("signature with another context: got %v, want ErrPQBadSignature", err)
	}
}

func TestPQTxOtherChainRejected(t *testing.T) {
	tx, _ := pqSign(t, big.NewInt(5552020), PQTxContext, nil) // signed for mainnet
	if _, err := Sender(pqSigner(), tx); !errors.Is(err, ErrInvalidChainId) {
		t.Fatalf("mainnet-signed tx on 5552077: got %v, want ErrInvalidChainId", err)
	}
}

func TestPQTxBadAlgAndSizesRejected(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, func(p *PQTx) { p.Alg = 9 })
	if _, err := Sender(pqSigner(), tx); !errors.Is(err, ErrPQUnknownAlg) {
		t.Fatalf("alg 9: got %v, want ErrPQUnknownAlg", err)
	}
	good, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	short := good.inner.copy().(*PQTx)
	short.Signature = short.Signature[:100]
	if _, err := Sender(pqSigner(), NewTx(short)); !errors.Is(err, ErrPQBadSigSize) {
		t.Fatalf("short signature: got %v, want ErrPQBadSigSize", err)
	}
	shortKey := good.inner.copy().(*PQTx)
	shortKey.PubKey = shortKey.PubKey[:10]
	if _, err := Sender(pqSigner(), NewTx(shortKey)); !errors.Is(err, ErrPQBadKeySize) {
		t.Fatalf("short key: got %v, want ErrPQBadKeySize", err)
	}
}

func TestPQTxNoECDSASigning(t *testing.T) {
	tx, _ := pqSign(t, pqTestChainID, PQTxContext, nil)
	if _, err := tx.WithSignature(pqSigner(), make([]byte, 65)); !errors.Is(err, ErrPQNoECDSASignature) {
		t.Fatalf("ECDSA signature on a PQ tx: got %v, want ErrPQNoECDSASignature", err)
	}
}

func TestPQTxBinaryRoundTrip(t *testing.T) {
	tx, addr := pqSign(t, pqTestChainID, PQTxContext, nil)
	raw, err := tx.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != PQTxType {
		t.Fatalf("envelope type byte %d, want 5", raw[0])
	}
	var dec Transaction
	if err := dec.UnmarshalBinary(raw); err != nil {
		t.Fatal(err)
	}
	if dec.Hash() != tx.Hash() {
		t.Fatal("hash changed across encode/decode")
	}
	if from, err := Sender(pqSigner(), &dec); err != nil || from != addr {
		t.Fatalf("decoded tx sender %x %v", from, err)
	}
	// RLP (network / block body) encoding too.
	var buf bytes.Buffer
	if err := tx.EncodeRLP(&buf); err != nil {
		t.Fatal(err)
	}
	var dec2 Transaction
	if err := rlp.DecodeBytes(buf.Bytes(), &dec2); err != nil || dec2.Hash() != tx.Hash() {
		t.Fatalf("RLP envelope decode: %v", err)
	}
}

func TestPQTxJSONRoundTrip(t *testing.T) {
	tx, addr := pqSign(t, pqTestChainID, PQTxContext, nil)
	js, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	var dec Transaction
	if err := json.Unmarshal(js, &dec); err != nil {
		t.Fatal(err)
	}
	if dec.Hash() != tx.Hash() {
		t.Fatal("hash changed across JSON")
	}
	if from, err := Sender(pqSigner(), &dec); err != nil || from != addr {
		t.Fatalf("JSON-decoded tx sender %x %v", from, err)
	}
}

func TestPQReceiptRoundTrip(t *testing.T) {
	r := &Receipt{Type: PQTxType, Status: ReceiptStatusSuccessful, CumulativeGasUsed: 28464, Logs: []*Log{}}
	raw, err := r.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var dec Receipt
	if err := dec.UnmarshalBinary(raw); err != nil {
		t.Fatalf("type-5 receipt did not decode: %v", err)
	}
	if dec.Type != PQTxType || dec.CumulativeGasUsed != 28464 {
		t.Fatalf("receipt fields changed: type %d gas %d", dec.Type, dec.CumulativeGasUsed)
	}
}
