// Copyright 2026 WindPay. Modification of the go-ethereum library, GNU GPL v3.

// pqtx creates ML-DSA-44 keys and sends WindPay type-5 (ML-DSA) transactions.
//
//	pqtx keygen  -out key.json
//	pqtx address -key key.json
//	pqtx pubkey  -key key.json
//	pqtx send    -key key.json -from OLDADDR ...   (an account linked to this key)
//	pqtx send    -key key.json -rpc URL -to ADDR -value WEI -gasprice WEI
//	             [-gas N] [-data HEX] [-corrupt] [-spoof-from ADDR]
//
// -corrupt and -spoof-from exist to prove the node rejects bad transactions:
// -corrupt flips one signature bit after signing; -spoof-from signs a
// transaction that claims another address as its sender.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa44"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/params"
)

type keyFile struct {
	Alg       uint8          `json:"alg"`
	Seed      hexutil.Bytes  `json:"seed"`
	PublicKey hexutil.Bytes  `json:"publicKey"`
	Address   common.Address `json:"address"`
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "pqtx: "+format+"\n", a...)
	os.Exit(1)
}

func loadKey(path string) (*mldsa44.PrivateKey, keyFile) {
	raw, err := os.ReadFile(path)
	if err != nil {
		die("read key: %v", err)
	}
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		die("parse key: %v", err)
	}
	if kf.Alg != types.PQAlgMLDSA44 || len(kf.Seed) != mldsa44.SeedSize {
		die("key file is not an ML-DSA-44 seed")
	}
	var seed [mldsa44.SeedSize]byte
	copy(seed[:], kf.Seed)
	pk, sk := mldsa44.NewKeyFromSeed(&seed)
	pub, _ := pk.MarshalBinary()
	if types.PQAddress(types.PQAlgMLDSA44, pub) != kf.Address {
		die("key file address does not match its seed")
	}
	kf.PublicKey = pub
	return sk, kf
}

func keygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "", "file to write the new key to (must not exist)")
	fs.Parse(args)
	if *out == "" {
		die("keygen: -out is required")
	}
	var seed [mldsa44.SeedSize]byte
	if _, err := rand.Read(seed[:]); err != nil {
		die("random: %v", err)
	}
	pk, _ := mldsa44.NewKeyFromSeed(&seed)
	pub, _ := pk.MarshalBinary()
	kf := keyFile{Alg: types.PQAlgMLDSA44, Seed: seed[:], PublicKey: pub, Address: types.PQAddress(types.PQAlgMLDSA44, pub)}
	raw, _ := json.MarshalIndent(kf, "", "  ")
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		die("create %s: %v", *out, err)
	}
	defer f.Close()
	if _, err := f.Write(raw); err != nil {
		die("write: %v", err)
	}
	fmt.Println(kf.Address.Hex())
}

func send(args []string) {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	keyPath := fs.String("key", "", "ML-DSA key file")
	rpcURL := fs.String("rpc", "http://127.0.0.1:8545", "node RPC")
	toHex := fs.String("to", "", "recipient address")
	value := fs.String("value", "0", "value in wei")
	gasPrice := fs.String("gasprice", "476190476191", "gas price in wei")
	gas := fs.Uint64("gas", 0, "gas limit (default: 21000 + 2 gas per key/signature byte)")
	dataHex := fs.String("data", "", "call data, hex")
	corrupt := fs.Bool("corrupt", false, "TEST: flip one signature bit after signing")
	spoof := fs.String("spoof-from", "", "TEST: claim this address as the sender")
	fromFlag := fs.String("from", "", "send for this account: an old account linked to this key in the Key Registry")
	fs.Parse(args)
	if *keyPath == "" || *toHex == "" {
		die("send: -key and -to are required")
	}
	if !common.IsHexAddress(*toHex) {
		die("send: bad -to address")
	}
	sk, kf := loadKey(*keyPath)
	val, ok := new(big.Int).SetString(*value, 10)
	if !ok {
		die("send: bad -value")
	}
	price, ok := new(big.Int).SetString(*gasPrice, 10)
	if !ok {
		die("send: bad -gasprice")
	}
	var data []byte
	if *dataHex != "" {
		var err error
		if data, err = hexutil.Decode(*dataHex); err != nil {
			die("send: bad -data: %v", err)
		}
		if *gas == 0 {
			die("send: -gas is required with -data")
		}
	}
	if *gas == 0 {
		*gas = params.TxGas + uint64(mldsa44.PublicKeySize+mldsa44.SignatureSize)*params.WindpayPQSigByteGas
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := ethclient.Dial(*rpcURL)
	if err != nil {
		die("dial: %v", err)
	}
	chainID, err := client.ChainID(ctx)
	if err != nil {
		die("chain id: %v", err)
	}
	from := kf.Address
	if *fromFlag != "" {
		if !common.IsHexAddress(*fromFlag) {
			die("send: bad -from address")
		}
		from = common.HexToAddress(*fromFlag)
	}
	if *spoof != "" {
		from = common.HexToAddress(*spoof)
	}
	nonce, err := client.PendingNonceAt(ctx, from)
	if err != nil {
		die("nonce: %v", err)
	}
	to := common.HexToAddress(*toHex)
	inner := &types.PQTx{
		ChainID: chainID, Nonce: nonce, GasTipCap: price, GasFeeCap: price, Gas: *gas,
		To: &to, Value: val, Data: data,
		From: from, Alg: types.PQAlgMLDSA44, PubKey: kf.PublicKey,
	}
	h := types.LatestSignerForChainID(chainID).Hash(types.NewTx(inner))
	sig := make([]byte, mldsa44.SignatureSize)
	if err := mldsa44.SignTo(sk, h[:], types.PQTxContext, true, sig); err != nil {
		die("sign: %v", err)
	}
	if *corrupt {
		sig[100] ^= 1
	}
	inner.Signature = sig
	tx := types.NewTx(inner)
	raw, _ := tx.MarshalBinary()
	fmt.Printf("from      %s\nnonce     %d\ngas       %d\nsize      %d bytes\ntx        %s\n", from.Hex(), nonce, *gas, len(raw), tx.Hash().Hex())

	if err := client.SendTransaction(ctx, tx); err != nil {
		fmt.Printf("REJECTED  %v\n", err)
		os.Exit(2)
	}
	for {
		r, err := client.TransactionReceipt(ctx, tx.Hash())
		if err == nil {
			fmt.Printf("block     %d\nstatus    %d\ngasUsed   %d\n", r.BlockNumber, r.Status, r.GasUsed)
			return
		}
		select {
		case <-ctx.Done():
			die("no receipt after 90s")
		case <-time.After(time.Second):
		}
	}
}

func main() {
	if len(os.Args) < 2 {
		die("usage: pqtx keygen|address|send ...")
	}
	switch os.Args[1] {
	case "keygen":
		keygen(os.Args[2:])
	case "address":
		fs := flag.NewFlagSet("address", flag.ExitOnError)
		k := fs.String("key", "", "key file")
		fs.Parse(os.Args[2:])
		_, kf := loadKey(*k)
		fmt.Println(kf.Address.Hex())
	case "pubkey":
		// The public key, hex, for the Key Registry: propose(1, <pubkey>).
		fs := flag.NewFlagSet("pubkey", flag.ExitOnError)
		k := fs.String("key", "", "key file")
		fs.Parse(os.Args[2:])
		_, kf := loadKey(*k)
		fmt.Println(kf.PublicKey.String())
	case "send":
		send(os.Args[2:])
	default:
		die("unknown command %q", os.Args[1])
	}
}
