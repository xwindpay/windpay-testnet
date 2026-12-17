package wnsguard

// Live cross-check against a real chain. The unit tests above run against a
// hand-built fake state, which proves the logic but not the storage layout: a
// slot computed one byte differently would read zero for ever and quietly
// allow or block the wrong accounts.
//
// This test reads the DEPLOYED WNSGuardState through eth_getStorageAt, runs
// MayTransact over it, and compares the answer with the contract's own
// mayTransact() view function. The two implementations must agree for every
// address, or the node and the chain disagree about who may transact.
//
// Skipped unless WNS_LIVE_RPC is set, so `go test ./...` stays hermetic:
//
//	WNS_LIVE_RPC=http://127.0.0.1:8555 \
//	WNS_LIVE_GUARD=0x3CF5... \
//	WNS_LIVE_ADDRS=0xaaa,0xbbb \
//	go test ./core/wnsguard/ -run TestLive -v

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

type rpcState struct {
	url string
	t   *testing.T
}

func (r *rpcState) call(method string, params ...any) string {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		r.t.Fatalf("marshal: %v", err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(r.url, "application/json", bytes.NewReader(body))
	if err != nil {
		r.t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	var out struct {
		Result string `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		r.t.Fatalf("%s: bad json %s", method, string(raw))
	}
	if out.Error != nil {
		r.t.Fatalf("%s: %s", method, out.Error.Message)
	}
	return out.Result
}

// GetState satisfies StateReader by asking the node for one storage slot.
func (r *rpcState) GetState(addr common.Address, key common.Hash) common.Hash {
	return common.HexToHash(r.call("eth_getStorageAt", addr.Hex(), key.Hex(), "latest"))
}

func (r *rpcState) blockTime() uint64 {
	var blk struct {
		Timestamp string `json:"timestamp"`
	}
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "eth_getBlockByNumber",
		"params": []any{"latest", false},
	})
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(r.url, "application/json", bytes.NewReader(body))
	if err != nil {
		r.t.Fatalf("eth_getBlockByNumber: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Result json.RawMessage `json:"result"`
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out)
	_ = json.Unmarshal(out.Result, &blk)
	return common.HexToHash(blk.Timestamp).Big().Uint64()
}

// contractSaysMayTransact calls mayTransact(address) on the guard itself.
func (r *rpcState) contractSaysMayTransact(guard, addr common.Address) bool {
	const selector = "0x45a334bd" // cast sig "mayTransact(address)"
	data := selector + fmt.Sprintf("%064s", strings.TrimPrefix(strings.ToLower(addr.Hex()), "0x"))
	res := r.call("eth_call", map[string]string{"to": guard.Hex(), "data": data}, "latest")
	return common.HexToHash(res).Big().Sign() != 0
}

func TestLiveAgreesWithDeployedContract(t *testing.T) {
	url := os.Getenv("WNS_LIVE_RPC")
	guardHex := os.Getenv("WNS_LIVE_GUARD")
	addrsCSV := os.Getenv("WNS_LIVE_ADDRS")
	if url == "" || guardHex == "" || addrsCSV == "" {
		t.Skip("set WNS_LIVE_RPC, WNS_LIVE_GUARD and WNS_LIVE_ADDRS to run the live cross-check")
	}
	if !common.IsHexAddress(guardHex) {
		t.Fatalf("WNS_LIVE_GUARD is not an address: %q", guardHex)
	}
	guard := common.HexToAddress(guardHex)

	prevC, prevE := Contract(), Emergency()
	SetContract(guard)
	SetEmergency(common.Address{}) // the contract has no such concept; keep them comparable
	t.Cleanup(func() { SetContract(prevC); SetEmergency(prevE) })

	st := &rpcState{url: url, t: t}
	now := st.blockTime()
	t.Logf("guard %s, latest block timestamp %d", guard.Hex(), now)
	t.Logf("guardEnabled=%v registrar=%s", GuardActive(st), Registrar(st).Hex())

	for _, a := range strings.Split(addrsCSV, ",") {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if !common.IsHexAddress(a) {
			t.Fatalf("not an address: %q", a)
		}
		addr := common.HexToAddress(a)

		fromGo := MayTransact(st, addr, now)
		fromContract := st.contractSaysMayTransact(guard, addr)

		if fromGo != fromContract {
			t.Errorf("DISAGREEMENT for %s: node says %v, contract says %v", addr.Hex(), fromGo, fromContract)
		} else {
			t.Logf("  %s  node=%v contract=%v  agree  (exempt=%v name=%s)",
				addr.Hex(), fromGo, fromContract,
				IsExempt(st, addr),
				st.GetState(guard, mapSlot(addr, activeNameSlot)).Hex()[:12]+"...")
		}
	}
}
