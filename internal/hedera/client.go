// Package hedera builds SDK clients from a fixed node list. hiero.ClientForTestnet
// fetches the address book in its constructor with no timeout and can hang startup.
package hedera

import (
	"fmt"

	hiero "github.com/hiero-ledger/hiero-sdk-go/v2/sdk"
)

var nodes = map[string]map[string]string{
	"testnet": {
		"0.testnet.hedera.com:50211": "0.0.3",
		"1.testnet.hedera.com:50211": "0.0.4",
		"2.testnet.hedera.com:50211": "0.0.5",
		"3.testnet.hedera.com:50211": "0.0.6",
	},
	"mainnet": {
		"35.237.200.180:50211": "0.0.3",
		"35.186.191.247:50211": "0.0.4",
		"35.192.2.25:50211":    "0.0.5",
		"35.199.161.108:50211": "0.0.6",
		"35.203.82.240:50211":  "0.0.7",
		"35.236.5.219:50211":   "0.0.8",
	},
}

var mirrors = map[string]string{
	"testnet": "testnet.mirrornode.hedera.com:443",
	"mainnet": "mainnet-public.mirrornode.hedera.com:443",
}

// Client returns a client for "testnet" or "mainnet" that never blocks on startup.
func Client(network string) (*hiero.Client, error) {
	list, ok := nodes[network]
	if !ok {
		return nil, fmt.Errorf("unknown network %q", network)
	}
	m := make(map[string]hiero.AccountID, len(list))
	for addr, id := range list {
		acct, err := hiero.AccountIDFromString(id)
		if err != nil {
			return nil, err
		}
		m[addr] = acct
	}
	c := hiero.ClientForNetwork(m)
	c.SetMirrorNetwork([]string{mirrors[network]})
	if network == "testnet" {
		c.SetLedgerID(*hiero.NewLedgerIDTestnet())
	} else {
		c.SetLedgerID(*hiero.NewLedgerIDMainnet())
	}
	return c, nil
}
