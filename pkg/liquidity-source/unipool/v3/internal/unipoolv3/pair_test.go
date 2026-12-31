package unipoolv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// units is n whole tokens of 18 decimals.
func units(n uint64) uint256.Int { return fp.MulU(fp.WAD, n) }

// percentRay is n hundredths in RAY.
func percentRay(n uint64) uint256.Int {
	ray := fp.MulU(fp.RAY, n)
	return fp.DivU(&ray, 100)
}

// balancedPair is a pair of two tokens of 18 decimals with 1,000,000 of each on its curve and nothing else: its spot and
// both its band anchors are 1, tick 0's price, and a swap pays no fee.
func balancedPair(t *testing.T) *State {
	const ann, gamma, readAt = 4_000_000, 10_000_000_000_000_000, 1_000_000
	million := units(1_000_000)
	d, ok := curve.TryGetD(&curve.Steps{}, uint256.NewInt(ann), uint256.NewInt(gamma), &million, &million)
	require.True(t, ok)
	side := Token{PricingReserve: million, InterestMultiplier: *fp.RAY, SupplyIndex: *fp.RAY, TotalSupplyShares: million,
		ReserveShares: million, BalanceOf: million, OptimalPointBps: 9_000, LendFactorBps: 10_000}
	return &State{
		Pair: Pair{Precision0: 1, Precision1: 1, BorrowLimitBps: 9_000, SwapPriceToleranceBps: 10_000, MaxFillTicks: 32,
			InvariantDAnn: ann, InvariantDGamma: gamma, FutureAnn: ann, FutureGamma: gamma, InitialAnn: ann,
			InitialGamma: gamma, UtilizationKinkBps: 10_000, PriceDecay: 300, PriceTimestamp: readAt, MaTime: 12_000,
			AllowedExtraProfit: 2_000_000_000_000, AdjustmentStep: 500_000_000_000_000, PriceScale: *fp.WAD, InvariantD: d,
			PriceOracle: *fp.WAD, LastPrices: *fp.WAD, XcpProfit: *fp.WAD, VirtualPrice: *fp.WAD, PriceBuy: *fp.WAD,
			PriceSell: *fp.WAD, MinTokenAmount0: units(1), MinTokenAmount1: units(1), LastUpdateTimestamp: readAt,
			TickGrid: tickmath.Grid{LnBase: 100_000_000_000_000, MinTick: -200_000, MaxTick: 200_000}, LpSupply: million},
		Token:  [2]Token{side, side},
		ReadAt: Block{Number: 1, Timestamp: readAt},
	}
}

// addOrder rests an order of principal on side at tick, placed at a supply index of 1; ticks come in ascending order.
func addOrder(st *State, side uint8, tick int32, principal uint256.Int, isLent bool) {
	order := ExecTick{Tick: tick, Populated: true}
	token := &st.Token[side]
	token.OrderBalance = fp.Add(&token.OrderBalance, &principal)
	bucket := ExecBucket{RemainingFactor: *fp.RAY, Count: 1, FilledYieldValue: principal}
	if isLent {
		bucket.OrderNormShares, bucket.RestingShares, bucket.OrderYieldPrincipalNorm = principal, principal, principal
		order.Lent = SubBucket{Tag: execmath.SlotOpen, Bucket: bucket}
		token.LentOrderTotal = fp.Add(&token.LentOrderTotal, &principal)
		token.TotalSupplyShares = fp.Add(&token.TotalSupplyShares, &principal)
	} else {
		bucket.OrderFixedNorm = principal
		order.Dead = SubBucket{Tag: execmath.SlotOpen, Bucket: bucket}
	}
	st.Exec[side].Ticks = append(st.Exec[side].Ticks, order)
}

// swapped is the swap of amountIn on st in the block st was read at. The swap counting its hinted path and the one sent
// with the hint must return it too, to the state after.
func swapped(t *testing.T, st *State, isToken0Out bool, amountIn uint256.Int) *SwapResult {
	now := st.ReadAt.Timestamp
	res, err := SwapExactIn(st, isToken0Out, &amountIn, now)
	require.NoError(t, err)
	counted, err := SwapExactInCounted(st, isToken0Out, &amountIn, now, 1)
	require.NoError(t, err)
	hinted, err := SwapExactInHint(st, isToken0Out, &amountIn, now, res.KStar)
	require.NoError(t, err)
	for _, other := range []*SwapResult{counted, hinted} {
		require.Equal(t, res.AmountOut, other.AmountOut)
		require.Equal(t, res.KStar, other.KStar)
		require.Equal(t, res.Post, other.Post)
	}
	return res
}
