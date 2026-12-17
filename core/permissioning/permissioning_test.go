package permissioning

import (
	"encoding/binary"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// fakeState answers GetState from a fixed map and records every slot asked for,
// so a test can assert both the decision and the exact slot it was derived from.
type fakeState struct {
	slots map[common.Hash]common.Hash
	asked []common.Hash
}

func newFakeState() *fakeState {
	return &fakeState{slots: make(map[common.Hash]common.Hash)}
}

func (f *fakeState) GetState(_ common.Address, key common.Hash) common.Hash {
	f.asked = append(f.asked, key)
	return f.slots[key]
}

var (
	testContract = common.HexToAddress("0xE331898d7658B248be8BdCA7c52FE70515aAEA20")
	testAddr     = common.HexToAddress("0x00000000000000000000000000000000DeaDBeef")
)

// recordSlot is the slot _records[addr] is expected to occupy: the documented
// mapping formula keccak256(abi.encode(key, p)) with p = 2.
func recordSlot(addr common.Address) common.Hash {
	return crypto.Keccak256Hash(
		common.LeftPadBytes(addr.Bytes(), 32),
		common.LeftPadBytes([]byte{recordsSlot}, 32),
	)
}

// packRecord builds the first slot of a BlockRecord the way Solidity packs it:
// from the least significant byte upward -- isBlocked (1 byte), blockedAt (8),
// expiresAt (8). In a big-endian 32-byte word that places isBlocked at index 31,
// blockedAt at 23:31 and expiresAt at 15:23.
func packRecord(isBlocked bool, blockedAt, expiresAt uint64) common.Hash {
	var w common.Hash
	if isBlocked {
		w[31] = 1
	}
	binary.BigEndian.PutUint64(w[23:31], blockedAt)
	binary.BigEndian.PutUint64(w[15:23], expiresAt)
	return w
}

func TestDisabledWithoutContract(t *testing.T) {
	SetContract(common.Address{})
	defer SetContract(common.Address{})

	if Enabled() {
		t.Fatal("Enabled() true with no contract configured")
	}
	st := newFakeState()
	st.slots[recordSlot(testAddr)] = packRecord(true, 1, 0)

	if IsBlocked(st, testAddr, 1_000_000) {
		t.Error("blocked while disabled; a node with no contract must block nobody")
	}
	if len(st.asked) != 0 {
		t.Errorf("read state while disabled: %d slots", len(st.asked))
	}
}

func TestNilStateIsNeverBlocked(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	if IsBlocked(nil, testAddr, 1_000_000) {
		t.Error("blocked with nil state; must fail open")
	}
}

func TestReadsTheDocumentedSlot(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	st.slots[recordSlot(testAddr)] = packRecord(true, 100, 0)

	if !IsBlocked(st, testAddr, 1_000_000) {
		t.Fatal("permanently blocked address reported as allowed")
	}

	// paused (slot 5) must be consulted, then the record slot.
	wantPaused := common.Hash{31: pausedSlot}
	wantRecord := recordSlot(testAddr)
	var sawPaused, sawRecord bool
	for _, k := range st.asked {
		if k == wantPaused {
			sawPaused = true
		}
		if k == wantRecord {
			sawRecord = true
		}
	}
	if !sawPaused {
		t.Errorf("paused slot never read; asked=%v", st.asked)
	}
	if !sawRecord {
		t.Errorf("record slot %x never read; asked=%v", wantRecord, st.asked)
	}
}

func TestPausedContractBlocksNobody(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	st.slots[common.Hash{31: pausedSlot}] = common.Hash{31: 1} // paused = true
	st.slots[recordSlot(testAddr)] = packRecord(true, 100, 0)

	if IsBlocked(st, testAddr, 1_000_000) {
		t.Error("blocked while the contract is paused; must mirror the contract's fail-open")
	}
}

func TestUnknownAddressIsAllowed(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	// Empty state: every slot reads zero.
	if IsBlocked(newFakeState(), testAddr, 1_000_000) {
		t.Error("address with no record reported as blocked")
	}
}

func TestTemporaryBlockExpiry(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	const expires = 2_000_000

	cases := []struct {
		name      string
		blockTime uint64
		want      bool
	}{
		{"well before expiry", expires - 1000, true},
		{"one second before expiry", expires - 1, true},
		{"exactly at expiry", expires, false},     // contract uses >=
		{"after expiry", expires + 1000, false},
	}

	for _, tc := range cases {
		st := newFakeState()
		st.slots[recordSlot(testAddr)] = packRecord(true, 1000, expires)

		if got := IsBlocked(st, testAddr, tc.blockTime); got != tc.want {
			t.Errorf("%s: blockTime=%d got blocked=%v want %v", tc.name, tc.blockTime, got, tc.want)
		}
	}
}

// A record whose flag byte is clear must stay allowed even when the expiry
// bytes are populated -- this catches reading the wrong byte of the packed slot.
func TestFlagByteIsAuthoritative(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	st.slots[recordSlot(testAddr)] = packRecord(false, 1000, 9_999_999)

	if IsBlocked(st, testAddr, 1_000_000) {
		t.Error("unblocked record reported as blocked; flag byte likely misread")
	}
}

// Two different addresses must resolve to different slots. If the key were
// built wrongly -- padding dropped, operands swapped -- distinct addresses
// could collide and one block would catch everyone.
func TestDistinctAddressesDistinctSlots(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	other := common.HexToAddress("0x1111111111111111111111111111111111111111")
	if recordSlot(testAddr) == recordSlot(other) {
		t.Fatal("two addresses produced the same record slot")
	}

	st := newFakeState()
	st.slots[recordSlot(testAddr)] = packRecord(true, 100, 0)

	if !IsBlocked(st, testAddr, 1_000_000) {
		t.Error("the blocked address was not blocked")
	}
	if IsBlocked(st, other, 1_000_000) {
		t.Error("an unrelated address was blocked; slot keying is wrong")
	}
}
