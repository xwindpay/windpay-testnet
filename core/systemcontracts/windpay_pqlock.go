// WindPay ML-DSA Key Registry, installed at windpayPQLockBlock.
//
// windpay_pqlock_code.hex is the runtime bytecode of
// core/pqkeys/WindpayKeyRegistry.sol, compiled with solc 0.8.24, optimizer on,
// 200 runs, EVM version shanghai (forge build). 1,222 bytes. Storage layout
// read back from the compiler: keyOf slot 0, pendingOf slot 1, which is what
// core/pqkeys reads and writes.
//
// The contract has no constructor and no initial storage, so installing the
// runtime code is the whole deployment.

package systemcontracts

import (
	_ "embed"
	"strings"

	"github.com/ethereum/go-ethereum/core/pqkeys"
)

//go:embed windpay_pqlock_code.hex
var windpayPQLockCodeRaw string

var windpayPQLockUpgrade = &Upgrade{
	UpgradeName: "windpayPQLock",
	Configs: []*UpgradeConfig{
		{
			ContractAddr: pqkeys.RegistryAddress,
			CommitUrl:    "windpay ML-DSA key registry (core/pqkeys/WindpayKeyRegistry.sol)",
			Code:         strings.TrimSpace(windpayPQLockCodeRaw),
		},
	},
}
