// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {Test} from "forge-std/Test.sol";
import {CreditGate, IERC20, IIdentityRegistry, IReputationRegistry} from "../src/CreditGate.sol";

/// Runs against Base mainnet: forge test --fork-url https://mainnet.base.org --match-contract Fork
contract CreditGateForkTest is Test {
    function testReadsCreditsGradeOnBase() public {
        if (block.chainid != 8453) return;
        CreditGate gate = new CreditGate(
            IERC20(0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913),
            IIdentityRegistry(0x8004A169FB4a3325136EB29fA0ceB6D2e539a432),
            IReputationRegistry(0x8004BAa17C55a88189AE136b182e5fdA19dE9b63),
            0xF7EA87eC08c6215F8e4E1Aa90283c3fb63171c66
        );
        (bool rated, int128 score) = gate.scoreOf(35699);
        assertTrue(rated);
        assertEq(score, 80);
        (rated,) = gate.scoreOf(1234348); // Credits itself: never self-rated
        assertFalse(rated);
    }
}
