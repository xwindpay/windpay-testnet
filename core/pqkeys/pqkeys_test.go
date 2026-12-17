// Copyright 2026 WindPay. Modification of the go-ethereum library, GNU LGPL v3.

package pqkeys

import (
	"bytes"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

type memState map[common.Address]map[common.Hash]common.Hash

func (m memState) GetState(a common.Address, k common.Hash) common.Hash { return m[a][k] }
func (m memState) SetState(a common.Address, k, v common.Hash) common.Hash {
	if m[a] == nil {
		m[a] = map[common.Hash]common.Hash{}
	}
	prev := m[a][k]
	m[a][k] = v
	return prev
}

func key(b byte) (common.Hash, common.Address) {
	pub := bytes.Repeat([]byte{b}, 1312)
	h := KeyHash(1, pub)
	return h, common.BytesToAddress(h[12:])
}

var old = common.HexToAddress("0x1111111111111111111111111111111111111111") // an ECDSA account

func propose(st memState, addr common.Address, h common.Hash) {
	st.SetState(RegistryAddress, PendingSlot(addr), h)
}

func TestSlotsMatchSolidityMappingLayout(t *testing.T) {
	// keccak256(abi.encode(address, uint256 slot)), the Solidity mapping rule.
	want := crypto.Keccak256Hash(common.LeftPadBytes(old[:], 32), common.LeftPadBytes([]byte{1}, 32))
	if PendingSlot(old) != want {
		t.Fatal("pendingOf slot differs from Solidity layout")
	}
	want0 := crypto.Keccak256Hash(common.LeftPadBytes(old[:], 32), make([]byte, 32))
	if ActiveSlot(old) != want0 {
		t.Fatal("keyOf slot differs from Solidity layout")
	}
}

func TestBeforeLockOnlyDerivedKey(t *testing.T) {
	st := memState{}
	h, derived := key(1)
	if _, err := CheckSender(st, false, derived, h); err != nil {
		t.Fatalf("fresh ML-DSA wallet: %v", err)
	}
	propose(st, old, h) // a pending key means nothing before the fork
	if _, err := CheckSender(st, false, old, h); !errors.Is(err, ErrKeyNotAllowed) {
		t.Fatalf("old account before lock fork: got %v", err)
	}
}

func TestSpoofedSenderRejected(t *testing.T) {
	st := memState{}
	h, _ := key(1)
	for _, lock := range []bool{false, true} {
		if _, err := CheckSender(st, lock, old, h); !errors.Is(err, ErrKeyNotAllowed) {
			t.Fatalf("lock=%v: a key with no link to the account: got %v", lock, err)
		}
	}
}

func TestLinkThenLock(t *testing.T) {
	st := memState{}
	h, _ := key(1)
	if Locked(st, old) {
		t.Fatal("locked before anything happened")
	}
	propose(st, old, h)
	if Locked(st, old) {
		t.Fatal("a pending key must not lock: only a signed transaction proves the key")
	}
	activate, err := CheckSender(st, true, old, h)
	if err != nil || !activate {
		t.Fatalf("first tx with pending key: activate=%v err=%v", activate, err)
	}
	topics, data := Activate(st, old, h)
	if !Locked(st, old) || Active(st, old) != h {
		t.Fatal("not locked after activation")
	}
	if st.GetState(RegistryAddress, PendingSlot(old)) != (common.Hash{}) {
		t.Fatal("pending not cleared")
	}
	if topics[0] != KeyActivatedTopic || common.BytesToAddress(topics[1][:]) != old || !bytes.Equal(data, h[:]) {
		t.Fatal("KeyActivated log wrong")
	}
	// Later transactions with the same key: allowed, no second activation.
	if activate, err := CheckSender(st, true, old, h); err != nil || activate {
		t.Fatalf("second tx: activate=%v err=%v", activate, err)
	}
}

func TestWrongPendingKeyCannotSign(t *testing.T) {
	st := memState{}
	h1, _ := key(1)
	h2, _ := key(2)
	propose(st, old, h1)
	if _, err := CheckSender(st, true, old, h2); !errors.Is(err, ErrKeyNotAllowed) {
		t.Fatalf("a key that was not proposed: got %v", err)
	}
}

func TestRotation(t *testing.T) {
	st := memState{}
	h1, _ := key(1)
	h2, _ := key(2)
	propose(st, old, h1)
	Activate(st, old, h1)
	propose(st, old, h2) // sent by the account with h1
	if _, err := CheckSender(st, true, old, h1); err != nil {
		t.Fatalf("old key must keep working until the new one signs: %v", err)
	}
	activate, err := CheckSender(st, true, old, h2)
	if err != nil || !activate {
		t.Fatalf("new key first tx: activate=%v err=%v", activate, err)
	}
	Activate(st, old, h2)
	if _, err := CheckSender(st, true, old, h1); !errors.Is(err, ErrKeyNotAllowed) {
		t.Fatalf("replaced key still signs: %v", err)
	}
}

func TestDerivedWalletRotationRetiresDerivedKey(t *testing.T) {
	st := memState{}
	h1, wallet := key(1)
	h2, _ := key(2)
	propose(st, wallet, h2)
	Activate(st, wallet, h2)
	if _, err := CheckSender(st, true, wallet, h1); !errors.Is(err, ErrKeyNotAllowed) {
		t.Fatalf("derived key after rotation away: got %v", err)
	}
}
