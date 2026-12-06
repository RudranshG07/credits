// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

interface IERC20 {
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

interface IIdentityRegistry {
    function ownerOf(uint256 agentId) external view returns (address);
}

interface IReputationRegistry {
    function getSummary(uint256 agentId, address[] calldata clientAddresses, string calldata tag1, string calldata tag2)
        external
        view
        returns (uint64 count, int128 summaryValue, uint8 summaryValueDecimals);
}

/// @title CreditGate
/// @notice An agent's spending account that only pays ERC-8004 agents Credits
/// rates well enough. Credits posts grades (0-100) to the ERC-8004
/// Reputation Registry; this contract reads them at payment time, so a
/// payment to an agent graded below the payer's minimum never leaves.
contract CreditGate {
    IERC20 public immutable token;
    IIdentityRegistry public immutable identity;
    IReputationRegistry public immutable reputation;
    /// @notice The grader whose feedback counts: Credits' wallet.
    address public immutable grader;

    string public constant TAG1 = "credits-grade";
    string public constant TAG2 = "x402";
    int128 public constant DEFAULT_MIN = 70; // grade B or better

    mapping(address => uint256) public balanceOf;
    mapping(address => int128) internal minScore_; // 0 means DEFAULT_MIN

    event Deposited(address indexed payer, uint256 amount);
    event Withdrawn(address indexed payer, uint256 amount);
    event MinScoreSet(address indexed payer, int128 minScore);
    event Paid(address indexed payer, uint256 indexed agentId, address indexed to, uint256 amount, int128 score, string memo);
    event Refused(address indexed payer, uint256 indexed agentId, uint256 amount, int128 score, int128 minScore, bool rated);

    error InsufficientBalance(uint256 balance, uint256 amount);
    error TransferFailed();
    error BadMinScore();

    constructor(IERC20 token_, IIdentityRegistry identity_, IReputationRegistry reputation_, address grader_) {
        token = token_;
        identity = identity_;
        reputation = reputation_;
        grader = grader_;
    }

    function deposit(uint256 amount) external {
        if (!token.transferFrom(msg.sender, address(this), amount)) revert TransferFailed();
        balanceOf[msg.sender] += amount;
        emit Deposited(msg.sender, amount);
    }

    function withdraw(uint256 amount) external {
        uint256 bal = balanceOf[msg.sender];
        if (bal < amount) revert InsufficientBalance(bal, amount);
        balanceOf[msg.sender] = bal - amount;
        if (!token.transfer(msg.sender, amount)) revert TransferFailed();
        emit Withdrawn(msg.sender, amount);
    }

    /// @notice The lowest Credits score (1-100) this payer will pay. Default 70.
    function setMinScore(int128 min) external {
        if (min < 1 || min > 100) revert BadMinScore();
        minScore_[msg.sender] = min;
        emit MinScoreSet(msg.sender, min);
    }

    function minScore(address payer) public view returns (int128) {
        int128 m = minScore_[payer];
        return m == 0 ? DEFAULT_MIN : m;
    }

    /// @notice Credits' average score for an agent, read from the Reputation Registry.
    function scoreOf(uint256 agentId) public view returns (bool rated, int128 score) {
        address[] memory clients = new address[](1);
        clients[0] = grader;
        (uint64 count, int128 value, uint8 decimals) = reputation.getSummary(agentId, clients, TAG1, TAG2);
        if (count == 0) return (false, 0);
        score = value;
        for (uint8 i = 0; i < decimals; i++) {
            score /= 10;
        }
        return (true, score);
    }

    /// @notice Pay an ERC-8004 agent's owner, but only if Credits rates it at
    /// or above the payer's minimum. An unrated or low-rated agent is refused:
    /// the funds stay in the payer's balance and a Refused event is emitted.
    /// @return paid whether the payment went through
    function pay(uint256 agentId, uint256 amount, string calldata memo) external returns (bool paid) {
        uint256 bal = balanceOf[msg.sender];
        if (bal < amount) revert InsufficientBalance(bal, amount);
        (bool rated, int128 score) = scoreOf(agentId);
        int128 min = minScore(msg.sender);
        if (!rated || score < min) {
            emit Refused(msg.sender, agentId, amount, score, min, rated);
            return false;
        }
        address to = identity.ownerOf(agentId);
        balanceOf[msg.sender] = bal - amount;
        if (!token.transfer(to, amount)) revert TransferFailed();
        emit Paid(msg.sender, agentId, to, amount, score, memo);
        return true;
    }
}
