// Copyright 2026 WindPay. Modification of the go-ethereum library, GNU LGPL v3.

package types

// PQTx is a WindPay transaction signed with ML-DSA (NIST FIPS 204), a
// post-quantum signature scheme, instead of ECDSA over secp256k1.
//
// ML-DSA cannot recover the signer from the signature the way ECDSA does, so
// the transaction carries the sender address (From) and the public key
// (PubKey) explicitly. The node accepts it only if:
//
//  1. the signature verifies against PubKey over the signing hash, with the
//     context string PQTxContext; and
//  2. From is the address of that key: keccak256(Alg || PubKey)[12:].
//
// Rule 2 covers new ML-DSA wallets. Binding an existing ECDSA address to an
// ML-DSA key (the Key Registry) is a later step and will widen rule 2.

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	"github.com/cloudflare/circl/sign/mldsa/mldsa44"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// ML-DSA parameter sets, as carried in PQTx.Alg.
const (
	PQAlgMLDSA44 uint8 = 1 // users
	PQAlgMLDSA65 uint8 = 2 // reserved for validators (Fork B)
)

// PQTxContext is the FIPS 204 context string for transaction signatures. A
// signature made for another purpose (block seals, votes, vouchers) uses a
// different context and can never be replayed as a transaction signature.
var PQTxContext = []byte("windpay-tx-v1")

var (
	ErrPQUnknownAlg       = errors.New("pq tx: unknown signature algorithm")
	ErrPQBadKeySize       = errors.New("pq tx: wrong public key size")
	ErrPQBadSigSize       = errors.New("pq tx: wrong signature size")
	ErrPQBadKey           = errors.New("pq tx: invalid public key")
	ErrPQBadSignature     = errors.New("pq tx: signature does not verify")
	ErrPQSenderMismatch   = errors.New("pq tx: from is not the address of the public key")
	ErrPQNoECDSASignature = errors.New("pq tx: carries an ML-DSA signature in its body, not v/r/s")
)

// PQTx represents a type-5 ML-DSA transaction.
type PQTx struct {
	ChainID    *big.Int
	Nonce      uint64
	GasTipCap  *big.Int // a.k.a. maxPriorityFeePerGas
	GasFeeCap  *big.Int // a.k.a. maxFeePerGas
	Gas        uint64
	To         *common.Address `rlp:"nil"` // nil means contract creation
	Value      *big.Int
	Data       []byte
	AccessList AccessList

	From      common.Address
	Alg       uint8
	PubKey    []byte
	Signature []byte // not part of the signing hash
}

func (tx *PQTx) copy() TxData {
	cpy := &PQTx{
		Nonce:      tx.Nonce,
		To:         copyAddressPtr(tx.To),
		Data:       common.CopyBytes(tx.Data),
		Gas:        tx.Gas,
		AccessList: make(AccessList, len(tx.AccessList)),
		Value:      new(big.Int),
		ChainID:    new(big.Int),
		GasTipCap:  new(big.Int),
		GasFeeCap:  new(big.Int),
		From:       tx.From,
		Alg:        tx.Alg,
		PubKey:     common.CopyBytes(tx.PubKey),
		Signature:  common.CopyBytes(tx.Signature),
	}
	copy(cpy.AccessList, tx.AccessList)
	if tx.Value != nil {
		cpy.Value.Set(tx.Value)
	}
	if tx.ChainID != nil {
		cpy.ChainID.Set(tx.ChainID)
	}
	if tx.GasTipCap != nil {
		cpy.GasTipCap.Set(tx.GasTipCap)
	}
	if tx.GasFeeCap != nil {
		cpy.GasFeeCap.Set(tx.GasFeeCap)
	}
	return cpy
}

func (tx *PQTx) txType() byte           { return PQTxType }
func (tx *PQTx) chainID() *big.Int      { return tx.ChainID }
func (tx *PQTx) accessList() AccessList { return tx.AccessList }
func (tx *PQTx) data() []byte           { return tx.Data }
func (tx *PQTx) gas() uint64            { return tx.Gas }
func (tx *PQTx) gasFeeCap() *big.Int    { return tx.GasFeeCap }
func (tx *PQTx) gasTipCap() *big.Int    { return tx.GasTipCap }
func (tx *PQTx) gasPrice() *big.Int     { return tx.GasFeeCap }
func (tx *PQTx) value() *big.Int        { return tx.Value }
func (tx *PQTx) nonce() uint64          { return tx.Nonce }
func (tx *PQTx) to() *common.Address    { return tx.To }

func (tx *PQTx) effectiveGasPrice(dst *big.Int, baseFee *big.Int) *big.Int {
	if baseFee == nil {
		return dst.Set(tx.GasFeeCap)
	}
	tip := dst.Sub(tx.GasFeeCap, baseFee)
	if tip.Cmp(tx.GasTipCap) > 0 {
		tip.Set(tx.GasTipCap)
	}
	return tip.Add(tip, baseFee)
}

// rawSignatureValues returns zeros: a PQTx has no ECDSA signature. Callers
// that test for a nil r (ethclient) still see a signed transaction.
func (tx *PQTx) rawSignatureValues() (v, r, s *big.Int) {
	return new(big.Int), new(big.Int), new(big.Int)
}

// setSignatureValues only records the chain id; ECDSA values do not apply.
// modernSigner.SignatureValues refuses PQTx, so WithSignature never gets here.
func (tx *PQTx) setSignatureValues(chainID, v, r, s *big.Int) {
	tx.ChainID = chainID
}

func (tx *PQTx) encode(b *bytes.Buffer) error {
	return rlp.Encode(b, tx)
}

func (tx *PQTx) decode(input []byte) error {
	return rlp.DecodeBytes(input, tx)
}

// sigHash is the hash the ML-DSA key signs: every field except Signature.
func (tx *PQTx) sigHash(chainID *big.Int) common.Hash {
	return prefixedRlpHash(
		PQTxType,
		[]any{
			chainID,
			tx.Nonce,
			tx.GasTipCap,
			tx.GasFeeCap,
			tx.Gas,
			tx.To,
			tx.Value,
			tx.Data,
			tx.AccessList,
			tx.From,
			tx.Alg,
			tx.PubKey,
		})
}

// PQAddress is the WindPay address of an ML-DSA public key:
// keccak256(alg || pubKey), last 20 bytes. ECDSA addresses are made the same
// way from the secp256k1 key; the alg byte keeps the two families apart.
func PQAddress(alg uint8, pubKey []byte) common.Address {
	return common.BytesToAddress(crypto.Keccak256([]byte{alg}, pubKey)[12:])
}

// PQKeySizes returns the public key and signature sizes for alg.
func PQKeySizes(alg uint8) (pub, sig int, err error) {
	switch alg {
	case PQAlgMLDSA44:
		return mldsa44.PublicKeySize, mldsa44.SignatureSize, nil
	case PQAlgMLDSA65:
		return mldsa65.PublicKeySize, mldsa65.SignatureSize, nil
	}
	return 0, 0, fmt.Errorf("%w: %d", ErrPQUnknownAlg, alg)
}

// VerifyPQSignature checks an ML-DSA signature with the given context.
// Sizes are checked before decoding so malformed input costs nothing.
func VerifyPQSignature(alg uint8, pubKey, msg, ctx, sig []byte) error {
	pubSize, sigSize, err := PQKeySizes(alg)
	if err != nil {
		return err
	}
	if len(pubKey) != pubSize {
		return fmt.Errorf("%w: %d bytes, want %d", ErrPQBadKeySize, len(pubKey), pubSize)
	}
	if len(sig) != sigSize {
		return fmt.Errorf("%w: %d bytes, want %d", ErrPQBadSigSize, len(sig), sigSize)
	}
	var ok bool
	switch alg {
	case PQAlgMLDSA44:
		var pk mldsa44.PublicKey
		if err := pk.UnmarshalBinary(pubKey); err != nil {
			return fmt.Errorf("%w: %v", ErrPQBadKey, err)
		}
		ok = mldsa44.Verify(&pk, msg, ctx, sig)
	case PQAlgMLDSA65:
		var pk mldsa65.PublicKey
		if err := pk.UnmarshalBinary(pubKey); err != nil {
			return fmt.Errorf("%w: %v", ErrPQBadKey, err)
		}
		ok = mldsa65.Verify(&pk, msg, ctx, sig)
	}
	if !ok {
		return ErrPQBadSignature
	}
	return nil
}

// pqSender returns the verified sender of a PQTx.
func pqSender(tx *Transaction, sighash common.Hash) (common.Address, error) {
	itx, ok := tx.inner.(*PQTx)
	if !ok {
		return common.Address{}, ErrTxTypeNotSupported
	}
	if err := VerifyPQSignature(itx.Alg, itx.PubKey, sighash[:], PQTxContext, itx.Signature); err != nil {
		return common.Address{}, err
	}
	// The signature is valid for PubKey. Whether PubKey may sign for From
	// depends on state (the Key Registry: an old account can be linked to an
	// ML-DSA key), which a signer cannot read. That rule is
	// core/pqkeys.CheckSender, enforced by the transaction pool and, as
	// consensus, by core/state_transition before anything executes. Nothing
	// may trust this From before those checks: see the type-5 guard in
	// parlia.IsSystemTransaction.
	return itx.From, nil
}

// PQKeyHash returns keccak256(alg || pubKey) of a PQTx, the fingerprint the
// Key Registry stores; ok is false for other types.
func (tx *Transaction) PQKeyHash() (h common.Hash, ok bool) {
	itx, ok := tx.inner.(*PQTx)
	if !ok {
		return common.Hash{}, false
	}
	return crypto.Keccak256Hash([]byte{itx.Alg}, itx.PubKey), true
}

// PQSigBytes is the number of public key and signature bytes the transaction
// carries; they are charged params.WindpayPQSigByteGas each. Zero for every
// other transaction type.
func (tx *Transaction) PQSigBytes() uint64 {
	if itx, ok := tx.inner.(*PQTx); ok {
		return uint64(len(itx.PubKey) + len(itx.Signature))
	}
	return 0
}

// PQFields returns the ML-DSA fields of a PQTx; ok is false for other types.
func (tx *Transaction) PQFields() (from common.Address, alg uint8, pubKey, sig []byte, ok bool) {
	itx, ok := tx.inner.(*PQTx)
	if !ok {
		return common.Address{}, 0, nil, nil, false
	}
	return itx.From, itx.Alg, itx.PubKey, itx.Signature, true
}
