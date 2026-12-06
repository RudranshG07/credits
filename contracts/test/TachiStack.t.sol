// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {Test} from "forge-std/Test.sol";
import {CreditGate, IERC20, IIdentityRegistry, IReputationRegistry} from "../src/CreditGate.sol";
import {MiniIdentityRegistry, MiniReputationRegistry, TestUSD} from "../src/tachi/MiniRegistries.sol";

contract TachiStackTest is Test {
    function testAllowedAndRefusedOnMiniRegistries() public {
        address credits = address(this);
        TestUSD usd = new TestUSD();
        MiniIdentityRegistry id = new MiniIdentityRegistry();
        MiniReputationRegistry rep = new MiniReputationRegistry(id);
        CreditGate gate = new CreditGate(
            IERC20(address(usd)), IIdentityRegistry(address(id)), IReputationRegistry(address(rep)), credits
        );
        uint256 good = id.register("base:35699", address(0x600D));
        uint256 bad = id.register("base:1", address(0xBAD));
        rep.giveFeedback(good, 80, 0, "credits-grade", "x402");
        rep.giveFeedback(bad, 40, 0, "credits-grade", "x402");
        usd.mint(credits, 1_000_000);
        usd.approve(address(gate), 30_000);
        gate.deposit(30_000);
        assertTrue(gate.pay(good, 10_000, "allowed"));
        assertFalse(gate.pay(bad, 10_000, "refused"));
        assertEq(usd.balanceOf(address(0x600D)), 10_000);
        assertEq(usd.balanceOf(address(0xBAD)), 0);
        assertEq(gate.balanceOf(credits), 20_000);
        // the registry refuses feedback from an agent's own owner
        uint256 mine = id.register("self", credits);
        vm.expectRevert(MiniReputationRegistry.SelfFeedback.selector);
        rep.giveFeedback(mine, 100, 0, "credits-grade", "x402");
    }
}
