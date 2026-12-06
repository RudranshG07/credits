// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// Minimal ERC-8004-style registries for chains that do not have the
/// official deployments yet (Tachi on Bitcoin). Same read interface that
/// CreditGate uses: ownerOf and getSummary.

contract MiniIdentityRegistry {
    uint256 public nextId = 1;
    mapping(uint256 => address) public ownerOf;
    mapping(uint256 => string) public tokenURI;

    event Registered(uint256 indexed agentId, string agentURI, address indexed owner);

    /// @notice Register an agent owned by `owner` (the caller registers on its behalf).
    function register(string calldata agentURI, address owner) external returns (uint256 id) {
        id = nextId++;
        ownerOf[id] = owner;
        tokenURI[id] = agentURI;
        emit Registered(id, agentURI, owner);
    }
}

contract MiniReputationRegistry {
    MiniIdentityRegistry public immutable identity;

    struct Total {
        uint64 count;
        int256 sum;
    }

    // agentId => client => keccak(tag1, tag2) => running total
    mapping(uint256 => mapping(address => mapping(bytes32 => Total))) internal totals;

    event NewFeedback(uint256 indexed agentId, address indexed client, int128 value, string tag1, string tag2);

    error SelfFeedback();

    constructor(MiniIdentityRegistry identity_) {
        identity = identity_;
    }

    /// ERC-8004's giveFeedback without endpoint, feedbackURI and hash.
    function giveFeedback(uint256 agentId, int128 value, uint8 decimals, string calldata tag1, string calldata tag2)
        external
    {
        require(decimals == 0, "decimals");
        if (identity.ownerOf(agentId) == msg.sender) revert SelfFeedback();
        _record(agentId, value, keccak256(abi.encode(tag1, tag2)));
        emit NewFeedback(agentId, msg.sender, value, tag1, tag2);
    }

    function _record(uint256 agentId, int128 value, bytes32 k) internal {
        Total storage t = totals[agentId][msg.sender][k];
        t.count++;
        t.sum += value;
    }

    function getSummary(uint256 agentId, address[] calldata clients, string calldata tag1, string calldata tag2)
        external
        view
        returns (uint64 count, int128 summaryValue, uint8 summaryValueDecimals)
    {
        bytes32 k = keccak256(abi.encode(tag1, tag2));
        int256 sum;
        for (uint256 i = 0; i < clients.length; i++) {
            Total storage t = totals[agentId][clients[i]][k];
            count += t.count;
            sum += t.sum;
        }
        if (count > 0) summaryValue = int128(sum / int256(uint256(count)));
        return (count, summaryValue, 0);
    }
}

/// Test dollar with 6 decimals and an open faucet, for chains without USDC.
contract TestUSD {
    string public constant name = "Test USD";
    string public constant symbol = "tUSD";
    uint8 public constant decimals = 6;
    uint256 public totalSupply;
    mapping(address => uint256) public balanceOf;
    mapping(address => mapping(address => uint256)) public allowance;

    event Transfer(address indexed from, address indexed to, uint256 value);
    event Approval(address indexed owner, address indexed spender, uint256 value);

    function mint(address to, uint256 amount) external {
        require(amount <= 1_000_000_000, "faucet limit");
        totalSupply += amount;
        balanceOf[to] += amount;
        emit Transfer(address(0), to, amount);
    }

    function approve(address spender, uint256 amount) external returns (bool) {
        allowance[msg.sender][spender] = amount;
        emit Approval(msg.sender, spender, amount);
        return true;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        emit Transfer(msg.sender, to, amount);
        return true;
    }

    function transferFrom(address from, address to, uint256 amount) external returns (bool) {
        allowance[from][msg.sender] -= amount;
        balanceOf[from] -= amount;
        balanceOf[to] += amount;
        emit Transfer(from, to, amount);
        return true;
    }
}
