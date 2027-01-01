package unipoolv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// A walk on an unpriced curve settles ticks while their write-down fits the 100 of the borrowed reserve, whatever they
// leave the curve. Its size is the principal, the interest that dies with the debt where a senior book carries it, and
// the front the surviving interest no longer backs. A tick's debt is twice its scaled debt.
func TestGateAdmitsTick_Disarmed(t *testing.T) {
	n := uint256.NewInt
	tick := func(amount, scaledDebt uint64) TickData {
		return TickData{Amount: *n(amount), ScaledDebt: *n(scaledDebt), Collateral: *n(1)}
	}
	for _, c := range []struct {
		name        string
		seniorBook  bool
		front       uint64
		first, next TickData
		want        bool
	}{
		{"principal of the whole reserve", false, 0, tick(60, 30), tick(40, 20), true},
		{"principal past it", false, 0, tick(60, 30), tick(41, 21), false},
		{"dead interest without a senior book", false, 0, tick(60, 40), tick(40, 30), true},
		{"first tick's dead interest, to the reserve", true, 0, tick(50, 30), tick(40, 20), true},
		{"first tick's dead interest, past it", true, 0, tick(50, 30), tick(41, 20), false},
		{"next tick's dead interest, to the reserve", true, 0, tick(50, 25), tick(40, 25), true},
		{"next tick's dead interest, past it", true, 0, tick(50, 25), tick(40, 26), false},
		{"front to the reserve", false, 10, tick(60, 60), tick(30, 30), true},
		{"front past it", false, 11, tick(60, 60), tick(30, 30), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			// after the front's two ticks: 50 of scaled debt on 100 of principal, so no interest is left to back it
			basis := gateBasis{Front: *n(c.front), ScaledBorrow: *n(140), TotalBorrowed: *n(190), Multiplier: percentRay(200),
				SeniorBook: c.seniorBook}
			x := &call{s: &State{}}
			gate := x.buildGateContext(true, false, &liquidationResult{Reserve0: *n(100), Reserve1: *n(1)}, &basis)
			require.False(t, gate.Armed)
			var effects liquidationEffects
			require.True(t, computeTickLiquidation(&gate, &c.first, &effects))
			before := effects
			require.Equal(t, c.want, computeTickLiquidation(&gate, &c.next, &effects))
			if !c.want {
				require.Equal(t, before, effects)
			}
		})
	}

	// the same first tick on a walk that priced: the 40 and 101 units it leaves are under the curve's least balances
	x := &call{s: &State{Pair: Pair{Precision0: 1, Precision1: 1, PriceScale: *fp.WAD}}}
	for _, isToken0 := range []bool{true, false} {
		result, first := liquidationResult{Reserve0: *n(100), Reserve1: *n(100)}, tick(60, 30)
		armed := x.buildGateContext(isToken0, true, &result, &gateBasis{Multiplier: percentRay(200)})
		require.False(t, computeTickLiquidation(&armed, &first, &liquidationEffects{}))
		disarmed := x.buildGateContext(isToken0, false, &result, &gateBasis{Multiplier: percentRay(200)})
		require.True(t, computeTickLiquidation(&disarmed, &first, &liquidationEffects{}))
	}
}

// drainedPair is a pair whose curve is out of ratio, 50 of token0 against 1,000,000 of token1, with token0 loans of the
// principals on successive ticks, each on a collateral of 40 of token1.
func drainedPair(t *testing.T, principals ...uint64) *State {
	st := balancedPair(t)
	borrowed, collateral := &st.Token[0], &st.Token[1]
	left := units(50)
	borrowed.PricingReserve, borrowed.ReserveShares, borrowed.TotalSupplyShares = left, left, left
	for i, principal := range principals {
		loan := TickData{ScaledDebt: units(principal), Amount: units(principal), Collateral: units(40)}
		st.Loans[0] = append(st.Loans[0], LoanTick{Tick: 100_000 + int32(i), Data: loan})
		borrowed.ScaledBorrow = fp.Add(&borrowed.ScaledBorrow, &loan.ScaledDebt)
		borrowed.TotalBorrowed = fp.Add(&borrowed.TotalBorrowed, &loan.Amount)
		collateral.CollateralBalance = fp.Add(&collateral.CollateralBalance, &loan.Collateral)
	}
	collateral.BalanceOf = fp.Add(&collateral.BalanceOf, &collateral.CollateralBalance)
	return st
}

// On an unpriced curve every loan of the drained side is due. The preamble settles the loans whose principal the reserve
// covers and parks the side at the first it does not, on the reserves its plan previewed: a swap taking token0 out is then
// refused for it.
func TestStabilizeEntry_UnpricedCurveStopsAtTheReserve(t *testing.T) {
	for _, c := range []struct {
		name       string
		principals []uint64
		settled    int
		left       uint64 // the token0 reserve left
	}{
		{"both fit", []uint64{30, 20}, 2, 0},
		{"the second does not", []uint64{30, 30}, 1, 20},
		{"none after the one that does not", []uint64{30, 21, 10}, 1, 20},
		{"the first does not", []uint64{51, 10}, 0, 50},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := drainedPair(t, c.principals...)
			in := units(1)
			_, err := SwapExactIn(st, true, &in, st.ReadAt.Timestamp)
			parked := c.settled < len(c.principals)
			if parked {
				require.Equal(t, revert.ErrUniPoolPairLiquidationParked, err)
			} else {
				require.Equal(t, revert.ErrUniPoolPairInsufficientSwapLiquidity, err)
			}

			post := *st
			x := &call{s: &post, now: st.ReadAt.Timestamp, work: &Work{}}
			preview := liquidationResult{Reserve0: st.Token[0].PricingReserve, Reserve1: st.Token[1].PricingReserve}
			entry, solve := x.entryTicks(&preview)
			require.Equal(t, curve.OutOfRatio, solve.Status)
			require.False(t, entry.Priced0)
			x.computeStableLiquidation(&preview, entry)

			x.stabilizeEntryFencedOut(false) // the side brought in is not fenced
			require.Equal(t, [2]bool{parked, false}, post.Tx.Parked)
			require.Equal(t, st.Loans[0][c.settled:], post.Loans[0])
			var open uint64
			for _, principal := range c.principals[c.settled:] {
				open += principal
			}
			seized := 40 * uint64(c.settled)
			require.Equal(t, units(open), post.Token[0].TotalBorrowed)
			require.Equal(t, units(c.left), post.Token[0].PricingReserve)
			require.Equal(t, units(c.left), post.Token[0].ReserveShares)
			require.Equal(t, units(1_000_000+seized), post.Token[1].PricingReserve)
			require.Equal(t, preview.Reserve0, post.Token[0].PricingReserve)
			require.Equal(t, preview.Reserve1, post.Token[1].PricingReserve)
			require.Equal(t, uint64(c.settled), preview.LiquidatedTicks0.Uint64())
		})
	}
}
