package unipoolv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// callOn is a call on a copy of st, seconds after it was read.
func callOn(st *State, seconds uint64) *call {
	post := *st
	return &call{s: &post, now: st.ReadAt.Timestamp + seconds, work: &Work{}}
}

// thrown is the revert run raises, nil when it returns.
func thrown(run func()) (err error) {
	defer revert.Recover(&err)
	run()
	return nil
}

// Without a loan the preamble accrues, advances the band and leaves neither side parked, the state its liquidations
// leave when none is due.
func TestStabilizeSwapEntry_NoLoan(t *testing.T) {
	st := balancedPair(t)
	st.Pair.PriceBuy = tickmath.PriceAtTick(100, st.Pair.TickGrid)
	st.Pair.PriceSell = tickmath.PriceAtTick(-100, st.Pair.TickGrid)
	st.Tx.Parked = [2]bool{true, true}
	for _, seconds := range []uint64{0, 150, 300} {
		for _, isToken0Out := range []bool{true, false} {
			alone, full := callOn(st, seconds), callOn(st, seconds)
			alone.stabilizeSwapEntry(isToken0Out)
			full.stabilizeEntryFencedOut(isToken0Out)
			require.Equal(t, full.s, alone.s)
			require.Equal(t, full.work, alone.work)
			require.Equal(t, [2]bool{}, alone.s.Tx.Parked)
			require.Equal(t, alone.now, alone.s.Pair.LastUpdateTimestamp)
			require.Equal(t, seconds == 0, alone.s.Pair.PriceBuy == st.Pair.PriceBuy)
			require.Equal(t, seconds == 300, alone.s.Pair.PriceBuy == st.Pair.PriceScale)
		}
	}
}

// A loan of either side is enough for the preamble to look for one due: here a token1 loan past the reserve, on a drained
// curve, parks its side.
func TestStabilizeSwapEntry_Loan(t *testing.T) {
	st := drainedPair(t, 51)
	mirrored := *st
	mirrored.Token[0], mirrored.Token[1] = st.Token[1], st.Token[0]
	mirrored.Loans[0], mirrored.Loans[1] = st.Loans[1], st.Loans[0]
	for i, s := range []*State{st, &mirrored} {
		isToken0Short := i == 0
		x := callOn(s, 0)
		require.Equal(t, revert.ErrUniPoolPairLiquidationParked, thrown(func() { x.stabilizeSwapEntry(isToken0Short) }))
		x = callOn(s, 0)
		require.NoError(t, thrown(func() { x.stabilizeSwapEntry(!isToken0Short) }))
		require.Equal(t, [2]bool{isToken0Short, !isToken0Short}, x.s.Tx.Parked)
	}
}

// Without a dynamic fee and a surcharge the rate is the LPs' plus the protocol's, below 100 %, whatever the swap. With
// either, it is swapFeePips, resolved on the curve.
func TestResolveSwapFeePips(t *testing.T) {
	in := units(300_000)
	for _, c := range []struct {
		name     string
		set      func(p *Pair)
		static   bool
		rate     uint32
		exceeded bool
	}{
		{"static", func(p *Pair) {}, true, 600, false},
		{"static, just below 100 %", func(p *Pair) { p.LpSwapFeePips = 999_899 }, true, 999_999, false},
		{"static, 100 %", func(p *Pair) { p.LpSwapFeePips = 999_900 }, true, 0, true},
		{"dynamic", func(p *Pair) { p.SwapFeeGamma, p.LpSwapOutFeePips = 10_000_000_000_000_000, 500 }, false, 600, false},
		{"surcharge under its start", func(p *Pair) { p.UtilizationFeeMaxPips = 1_000 }, false, 600, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := balancedPair(t)
			st.Pair.LpSwapFeePips, st.Pair.ProtocolSwapFeePips = 500, 100
			c.set(&st.Pair)
			for _, isToken0Out := range []bool{true, false} {
				x := callOn(st, 0)
				var static bool
				var want error
				if c.exceeded {
					want = revert.ErrUniPoolPairFeeExceedsMax
				}
				require.Equal(t, want, thrown(func() { static, _ = x.staticSwapFeePips() }))
				require.Equal(t, c.static && !c.exceeded, static)
				var resolved, whole uint32
				require.Equal(t, want, thrown(func() { resolved = x.resolveSwapFeePips(isToken0Out, &in) }))
				require.Equal(t, !c.static, x.work.DynamicFees == 1)
				require.Equal(t, want, thrown(func() { whole = x.swapFeePips(isToken0Out, &in) }))
				require.Equal(t, c.rate, resolved)
				require.Equal(t, whole, resolved)
			}
		})
	}
}

// At the spot a swap prices on the committed reserves and the D they solve to. Past it on the side it consumes, the band
// moves its basis onto other reserves, whose D nothing has solved; the other direction keeps the committed ones.
func TestSweepBasisOnStoredCurve(t *testing.T) {
	st := balancedPair(t)
	for _, isToken0Out := range []bool{true, false} {
		x := callOn(st, 0)
		basis, reserveD, spotOk, spot, anchored := x.sweepBasisOnStoredCurve(isToken0Out)
		require.Equal(t, x.curveState(), basis)
		require.Equal(t, st.Pair.InvariantD, reserveD)
		require.True(t, spotOk)
		require.Equal(t, st.Pair.PriceScale, spot)
		require.False(t, anchored)
	}

	st.Pair.PriceSell = tickmath.PriceAtTick(-100, st.Pair.TickGrid)
	x := callOn(st, 0)
	basis, reserveD, _, spot, anchored := x.sweepBasisOnStoredCurve(true)
	require.True(t, anchored)
	require.True(t, reserveD.IsZero())
	require.Equal(t, st.Pair.PriceScale, spot)
	require.True(t, basis.Reserve0.Lt(&st.Token[0].PricingReserve))
	require.True(t, basis.Reserve1.Gt(&st.Token[1].PricingReserve))
	at := curve.WalkEndSpot(&basis, true)
	var apart uint256.Int
	apart.Sub(&at, &st.Pair.PriceSell).Abs(&apart)
	require.True(t, apart.LtUint64(1e9), "the basis stands at %s", at.Dec())

	basis, reserveD, _, _, anchored = x.sweepBasisOnStoredCurve(false)
	require.False(t, anchored)
	require.Equal(t, st.Pair.InvariantD, reserveD)
	require.Equal(t, st.Token[0].PricingReserve, basis.Reserve0)
}
