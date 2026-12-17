package permissioning

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// testOwner is the real owner of the deployed mainnet blocklist contract,
// read back from slot 0 of its live state before this test was written.
var testOwner = common.HexToAddress("0xf4156E76902430bcBC1aa71d4b970f88b03ea348")

func ownerSlotKey() common.Hash { return common.Hash{31: ownerSlot} }

// Owner() must read slot 0 and take the low 20 bytes of the word, the way
// Solidity right-aligns an address in its own slot.
func TestOwnerReadsSlotZero(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	st.slots[ownerSlotKey()] = common.BytesToHash(testOwner.Bytes())

	if got := Owner(st); got != testOwner {
		t.Fatalf("Owner() = %v, want %v", got, testOwner)
	}
}

func TestOwnerUnknownWithoutContractOrState(t *testing.T) {
	SetContract(common.Address{})
	if got := Owner(newFakeState()); got != (common.Address{}) {
		t.Errorf("Owner() = %v with no contract, want zero", got)
	}

	SetContract(testContract)
	defer SetContract(common.Address{})
	if got := Owner(nil); got != (common.Address{}) {
		t.Errorf("Owner() = %v with nil state, want zero", got)
	}
}

// The break-glass rule: the owner is the only account that can call
// unblockAddress() or pause(), and both are transactions. If a blocked owner
// could not send, the fix would sit behind the fault it has to repair.
func TestOwnerIsNeverBlocked(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	st.slots[ownerSlotKey()] = common.BytesToHash(testOwner.Bytes())
	st.slots[recordSlot(testOwner)] = packRecord(true, 100, 0) // permanently blocked

	if IsBlocked(st, testOwner, 1_000_000) {
		t.Fatal("the contract owner was blocked; the unblock transaction can never be sent")
	}
}

// The exemption must be the owner and nobody else. A bug that compared the
// wrong bytes, or let a zero owner match a zero address, would quietly disable
// the whole blocklist.
func TestOwnerExemptionIsNarrow(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	other := common.HexToAddress("0x00000000000000000000000000000000DeaDBeef")

	st := newFakeState()
	st.slots[ownerSlotKey()] = common.BytesToHash(testOwner.Bytes())
	st.slots[recordSlot(other)] = packRecord(true, 100, 0)

	if !IsBlocked(st, other, 1_000_000) {
		t.Error("a blocked non-owner was allowed; the owner exemption is too wide")
	}
}

// With no owner in state, slot 0 reads as the zero address. The zero address
// must not then be exempt by accident -- and more importantly a blocked
// ordinary account must still be blocked.
func TestZeroOwnerDoesNotExemptZeroAddress(t *testing.T) {
	SetContract(testContract)
	defer SetContract(common.Address{})

	st := newFakeState()
	// No owner slot set: Owner() returns the zero address.
	st.slots[recordSlot(common.Address{})] = packRecord(true, 100, 0)

	if !IsBlocked(st, common.Address{}, 1_000_000) {
		t.Error("the zero address was exempted because the owner slot was empty")
	}
}
