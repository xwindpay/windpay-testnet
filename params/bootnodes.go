// Copyright 2015 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package params

import "github.com/ethereum/go-ethereum/common"

// MainnetBootnodes would hold the enode URLs of Windpay's P2P bootstrap nodes.
//
// It is deliberately EMPTY.
//
// Windpay does not operate public bootstrap nodes. Every node on the network
// runs with --nodiscover and peers from an explicit StaticNodes list, so there
// is nothing here for discovery to bootstrap from. To join, you need an enode
// address from the network operator and a config.toml that lists it - see
// config/config.toml in this repository and the "Running a node" section of the
// README.
//
// This list previously carried the inherited upstream BNB Smart Chain bootnodes
// (port 30311) under a comment claiming they were Windpay's. They were not: they
// belong to a different network, on a different P2P port, and a node started
// with them would spend forever trying to peer with BNB Smart Chain and never
// find Windpay. An empty list fails honestly and immediately; a wrong one fails
// slowly and misleadingly. Do not repopulate this with another chain's nodes.
var MainnetBootnodes = []string{}

// V5Bootnodes would hold discv5 bootstrap records.
//
// Also deliberately EMPTY, for the same reason. The entries previously here were
// Ethereum beacon-chain bootnodes (Teku, Prylab, Lighthouse, EF and Nimbus
// records inherited from upstream) and had nothing to do with this network.
//
// Windpay does not run discv5 discovery.
var V5Bootnodes = []string{}

// KnownDNSNetwork returns the address of a public DNS-based node list for the
// given genesis hash and protocol.
//
// Windpay publishes no DNS discovery tree, so this always returns the empty
// string, which callers already treat as "no DNS discovery configured".
//
// Upstream pointed this at Ethereum's ethdisco.net lists. Those enumerate
// Ethereum mainnet nodes; following them from a Windpay node would only produce
// peers that immediately reject us on a genesis mismatch. The parameters are
// kept so the call sites and the upstream signature are unchanged.
func KnownDNSNetwork(genesis common.Hash, protocol string) string {
	return ""
}
