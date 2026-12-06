// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {Test} from "forge-std/Test.sol";
import {CreditGate, IERC20, IIdentityRegistry, IReputationRegistry} from "../src/CreditGate.sol";

contract Token {
    mapping(address => uint256) public balanceOf;
    mapping(address => mapping(address => uint256)) public allowance;
    function mint(address to, uint256 a) external { balanceOf[to] += a; }
    function approve(address s, uint256 a) external returns (bool) { allowance[msg.sender][s] = a; return true; }
    function transfer(address to, uint256 a) external returns (bool) { balanceOf[msg.sender] -= a; balanceOf[to] += a; return true; }
    function transferFrom(address f, address to, uint256 a) external returns (bool) {
        allowance[f][msg.sender] -= a; balanceOf[f] -= a; balanceOf[to] += a; return true;
    }
}

contract Identity {
    mapping(uint256 => address) public ownerOf;
    function set(uint256 id, address o) external { ownerOf[id] = o; }
}

contract Reputation {
    struct S { uint64 count; int128 value; uint8 decimals; }
    mapping(uint256 => S) public s;
    address public expectGrader;
    function set(uint256 id, uint64 c, int128 v, uint8 d) external { s[id] = S(c, v, d); }
    function setGrader(address g) external { expectGrader = g; }
    function getSummary(uint256 id, address[] calldata clients, string calldata t1, string calldata t2)
        external view returns (uint64, int128, uint8)
    {
        require(clients.length == 1 && clients[0] == expectGrader, "wrong grader");
        require(keccak256(bytes(t1)) == keccak256("credits-grade") && keccak256(bytes(t2)) == keccak256("x402"), "wrong tags");
        S memory x = s[id];
        return (x.count, x.value, x.decimals);
    }
}

contract CreditGateTest is Test {
    Token usdc;
    Identity id;
    Reputation rep;
    CreditGate gate;
    address grader = address(0xC4ED175);
    address agent = address(0xA9E47);
    address good = address(0x600D);
    address bad = address(0xBAD);

    function setUp() public {
        usdc = new Token();
        id = new Identity();
        rep = new Reputation();
        rep.setGrader(grader);
        gate = new CreditGate(IERC20(address(usdc)), IIdentityRegistry(address(id)), IReputationRegistry(address(rep)), grader);
        id.set(1, good);
        id.set(2, bad);
        id.set(3, address(0x3));
        rep.set(1, 2, 80, 0); // B
        rep.set(2, 1, 40, 0); // D
        usdc.mint(agent, 1_000_000);
        vm.startPrank(agent);
        usdc.approve(address(gate), 1_000_000);
        gate.deposit(100_000);
        vm.stopPrank();
    }

    function testPaysWellRatedAgent() public {
        vm.prank(agent);
        assertTrue(gate.pay(1, 10_000, "weather lookup"));
        assertEq(usdc.balanceOf(good), 10_000);
        assertEq(gate.balanceOf(agent), 90_000);
    }

    function testRefusesLowRatedAgent() public {
        vm.prank(agent);
        assertFalse(gate.pay(2, 10_000, ""));
        assertEq(usdc.balanceOf(bad), 0);
        assertEq(gate.balanceOf(agent), 100_000);
    }

    function testRefusesUnratedAgent() public {
        vm.prank(agent);
        assertFalse(gate.pay(3, 10_000, ""));
        assertEq(usdc.balanceOf(address(0x3)), 0);
    }

    function testMinScoreAndDecimals() public {
        rep.set(1, 3, 8050, 2); // 80.50 -> 80
        (bool rated, int128 score) = gate.scoreOf(1);
        assertTrue(rated);
        assertEq(score, 80);
        vm.prank(agent);
        gate.setMinScore(85);
        vm.prank(agent);
        assertFalse(gate.pay(1, 10_000, ""));
        vm.prank(agent);
        vm.expectRevert(CreditGate.BadMinScore.selector);
        gate.setMinScore(101);
    }

    function testBalanceChecks() public {
        vm.prank(agent);
        vm.expectRevert(abi.encodeWithSelector(CreditGate.InsufficientBalance.selector, 100_000, 200_000));
        gate.pay(1, 200_000, "");
        vm.prank(agent);
        gate.withdraw(100_000);
        assertEq(usdc.balanceOf(agent), 1_000_000);
    }
}
