// Package erc8004 reads and writes the ERC-8004 (Trustless Agents)
// registries: agent identities and their reputation.
package erc8004

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RudranshG07/some/internal/evm"
)

// Deployed at the same CREATE2 addresses on every mainnet, including Base.
const (
	IdentityRegistry   = "0x8004A169FB4a3325136EB29fA0ceB6D2e539a432"
	ReputationRegistry = "0x8004BAa17C55a88189AE136b182e5fdA19dE9b63"
	BaseChainID        = 8453
	RegistrationType   = "https://eips.ethereum.org/EIPS/eip-8004#registration-v1"
)

// RegistryID is the CAIP-10 style id of the identity registry on a chain.
func RegistryID(chainID int64) string {
	return fmt.Sprintf("eip155:%d:%s", chainID, IdentityRegistry)
}

// Service is one endpoint an agent lists.
type Service struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Version  string `json:"version,omitempty"`
}

// Registration is an agent's registration file.
type Registration struct {
	Type           string    `json:"type"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Image          string    `json:"image,omitempty"`
	Services       []Service `json:"services"`
	Endpoints      []Service `json:"endpoints,omitempty"` // older drafts used "endpoints"
	X402Support    bool      `json:"x402Support"`
	Active         bool      `json:"active"`
	Registrations  []Reg     `json:"registrations"`
	SupportedTrust []string  `json:"supportedTrust,omitempty"`
}

type Reg struct {
	AgentID       json.Number `json:"agentId"`
	AgentRegistry string      `json:"agentRegistry"`
}

// AllServices merges services and the older endpoints list.
func (r *Registration) AllServices() []Service {
	return append(append([]Service{}, r.Services...), r.Endpoints...)
}

// Client talks to the registries through a wallet (which can also just read).
type Client struct {
	W    *evm.Wallet
	HTTP *http.Client
	IPFS string // gateway, e.g. https://ipfs.io/ipfs/
}

func New(w *evm.Wallet) *Client {
	return &Client{W: w, HTTP: &http.Client{Timeout: 12 * time.Second}, IPFS: "https://ipfs.io/ipfs/"}
}

// Register mints an agent identity pointing at agentURI and returns its id.
func (c *Client) Register(ctx context.Context, agentURI string) (*big.Int, string, error) {
	rc, err := c.W.Send(ctx, IdentityRegistry, evm.Call("register(string)", evm.Str(agentURI)))
	if err != nil {
		return nil, "", err
	}
	topic := "0x" + hex.EncodeToString(evm.Keccak([]byte("Registered(uint256,string,address)")))
	for _, l := range rc.Logs {
		if strings.EqualFold(l.Address, IdentityRegistry) && len(l.Topics) > 1 && strings.EqualFold(l.Topics[0], topic) {
			id, _ := new(big.Int).SetString(strings.TrimPrefix(l.Topics[1], "0x"), 16)
			return id, rc.Hash, nil
		}
	}
	return nil, rc.Hash, errors.New("erc8004: registered, but no Registered event in the receipt")
}

// SetAgentURI points an agent we own at a new registration file.
func (c *Client) SetAgentURI(ctx context.Context, id *big.Int, uri string) (string, error) {
	rc, err := c.W.Send(ctx, IdentityRegistry, evm.Call("setAgentURI(uint256,string)", evm.Uint(id), evm.Str(uri)))
	if err != nil {
		return "", err
	}
	return rc.Hash, nil
}

// AgentURI reads an agent's registration URI.
func (c *Client) AgentURI(ctx context.Context, id *big.Int) (string, error) {
	out, err := c.W.EthCall(ctx, IdentityRegistry, evm.Call("tokenURI(uint256)", evm.Uint(id)))
	if err != nil {
		return "", fmt.Errorf("agent %s not found: %w", id, err)
	}
	return evm.DecodeString(out)
}

// Owner reads who owns an agent identity.
func (c *Client) Owner(ctx context.Context, id *big.Int) (string, error) {
	out, err := c.W.EthCall(ctx, IdentityRegistry, evm.Call("ownerOf(uint256)", evm.Uint(id)))
	if err != nil || len(out) < 32 {
		return "", fmt.Errorf("agent %s not found", id)
	}
	return "0x" + hex.EncodeToString(out[12:32]), nil
}

// Fetch reads a registration file from a data:, https: or ipfs: URI.
func (c *Client) Fetch(ctx context.Context, uri string) (*Registration, error) {
	raw, err := c.read(ctx, strings.TrimSpace(uri))
	if err != nil {
		return nil, err
	}
	var r Registration
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("registration file is not valid JSON: %v", err)
	}
	return &r, nil
}

func (c *Client) read(ctx context.Context, uri string) ([]byte, error) {
	switch {
	case uri == "":
		return nil, errors.New("the agent has no registration URI")
	case strings.HasPrefix(uri, "data:"):
		meta, data, ok := strings.Cut(strings.TrimPrefix(uri, "data:"), ",")
		if !ok {
			return nil, errors.New("bad data: URI")
		}
		if strings.HasSuffix(meta, ";base64") {
			return base64.StdEncoding.DecodeString(data)
		}
		s, err := url.PathUnescape(data)
		return []byte(s), err
	case strings.HasPrefix(uri, "ipfs://"):
		return c.readIPFS(ctx, strings.TrimPrefix(strings.TrimPrefix(uri, "ipfs://"), "ipfs/"))
	case !strings.HasPrefix(uri, "https://") && !strings.HasPrefix(uri, "http://"):
		return nil, fmt.Errorf("unsupported registration URI scheme: %.40s", uri)
	}
	if _, cid, ok := strings.Cut(uri, "/ipfs/"); ok && cid != "" {
		if b, err := c.get(ctx, uri); !errors.Is(err, ErrUnavailable) {
			return b, err
		}
		return c.readIPFS(ctx, cid) // a public gateway turned us away; try others
	}
	return c.get(ctx, uri)
}

// ErrUnavailable means a gateway refused us (rate limit), so the agent
// could not be checked; it says nothing about the agent itself.
var ErrUnavailable = errors.New("registration file temporarily unavailable to Credits")

var gateways = []string{"https://ipfs.io/ipfs/", "https://dweb.link/ipfs/", "https://gateway.pinata.cloud/ipfs/", "https://w3s.link/ipfs/"}

func (c *Client) readIPFS(ctx context.Context, cid string) ([]byte, error) {
	list := gateways
	if c.IPFS != "" && c.IPFS != gateways[0] {
		list = append([]string{c.IPFS}, gateways...)
	}
	var last error
	for _, g := range list {
		b, err := c.get(ctx, g+cid)
		if err == nil || !errors.Is(err, ErrUnavailable) && !strings.Contains(err.Error(), "unreachable") {
			return b, err
		}
		last = err
	}
	if errors.Is(last, ErrUnavailable) {
		return nil, ErrUnavailable
	}
	return nil, fmt.Errorf("registration file not found on any IPFS gateway (%v)", last)
}

func (c *Client) get(ctx context.Context, uri string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registration file unreachable: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("%w (HTTP 429)", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registration file answered HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 256<<10))
}

// Feedback is one entry for the Reputation Registry.
type Feedback struct {
	AgentID     *big.Int
	Value       int64 // e.g. a 0-100 score
	Decimals    uint8
	Tag1, Tag2  string
	Endpoint    string
	FeedbackURI string
	Hash        []byte // keccak256 of the feedback file, or nil
}

// Give posts feedback from the client wallet. The registry refuses
// feedback from an agent's own owner or operators.
func (c *Client) Give(ctx context.Context, f Feedback) (*evm.Receipt, error) {
	h := make([]byte, 32)
	copy(h, f.Hash)
	return c.W.Send(ctx, ReputationRegistry, evm.Call("giveFeedback(uint256,int128,uint8,string,string,string,string,bytes32)",
		evm.Uint(f.AgentID), evm.Int(f.Value), evm.Uint64(uint64(f.Decimals)), evm.Str(f.Tag1), evm.Str(f.Tag2), evm.Str(f.Endpoint), evm.Str(f.FeedbackURI), evm.Bytes32(h)))
}
