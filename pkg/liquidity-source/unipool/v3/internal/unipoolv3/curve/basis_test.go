package curve

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// ann100 is the ann of an amplification of 100, 100·4·1e4.
var ann100 = u64(4_000_000)

// caught is the revert run raises, nil when it returns.
func caught(run func()) (err error) {
	defer revert.Recover(&err)
	run()
	return nil
}

// Two equal balances of 1e18 have their invariant at 2e18 and price at 1. At a gamma of 1e10, get_p has no value on a D
// 2.5e-9 under that invariant; the walk end reads the least D the balances admit there, so it still is 1, exactly.
func TestWalkEndSpot_CachedDUnderTheInvariant(t *testing.T) {
	c := State{Ann: ann100, Gamma: u64(10_000_000_000), PriceScale: *wad, D: dec("1999999995000000000"),
		Precision0: one, Precision1: one, Reserve0: *wad, Reserve1: *wad}
	require.Equal(t, revert.Panic(revert.PanicOverflow), caught(func() { GetPOnCachedD(&c) }))
	for _, isToken0Out := range []bool{true, false} {
		spot := WalkEndSpot(&c, isToken0Out)
		require.Equal(t, wad.Dec(), spot.Dec())
	}
}

// Away from the balance the D read decides the price: it is 2·√(x0·x1) + 2 to the unit when the cached one is under it.
func TestWalkEndSpot_LeastD(t *testing.T) {
	small := State{Ann: ann100, Gamma: u64(10_000_000_000), PriceScale: *wad, D: *MinD, Precision0: one, Precision1: one,
		Reserve0: dec("60000000000000000"), Reserve1: dec("50000000000000000")}
	large := State{Ann: ann100, Gamma: u64(10_000_000_000), PriceScale: dec("100000000000000000000000"),
		D: dec("200000424998602171278655"), Precision0: one, Precision1: u64(10_000_000_000),
		Reserve0: dec("100003062599301298138629"), Reserve1: u64(99_997_363)}
	for _, c := range []struct {
		State
		leastD string
	}{{small, "109544511501033224"}, {large, "200000425518087890455594"}} {
		value0, value1 := ValueBalances(&c.State)
		least := dec(c.leastD)
		getP := GetP(&c.Ann, &c.Gamma, &value0, &value1, &least)
		for _, isToken0Out := range []bool{true, false} {
			require.Equal(t, SpotFromGetP(&getP, &c.PriceScale, !isToken0Out), WalkEndSpot(&c.State, isToken0Out))
		}
	}

	// a leg's rounding left the large one's D 2.6e-9 under it: get_p has no value there, and the spot read is that of the
	// D its balances solve to, within 1e-7
	require.Equal(t, revert.Panic(revert.PanicOverflow), caught(func() { GetPOnCachedD(&large) }))
	value0, value1 := ValueBalances(&large)
	solvedD, ok := TryGetD(&Steps{}, &large.Ann, &large.Gamma, &value0, &value1)
	require.True(t, ok)
	solvedP := GetP(&large.Ann, &large.Gamma, &value0, &value1, &solvedD)
	solved := SpotFromGetP(&solvedP, &large.PriceScale, false)
	spot := WalkEndSpot(&large, true)
	apart, tolerance := fp.Dist(&spot, &solved), fp.DivU(&solved, 10_000_000)
	require.False(t, apart.Gt(&tolerance), "%s, the solved D's is %s", spot.Dec(), solved.Dec())
}

// A cached D its balances admit is read as it is, the least one included, and the spot rounds the way the leg walked.
func TestWalkEndSpot_AdmittedD(t *testing.T) {
	c := State{Ann: ann100, Gamma: u64(10_000_000_000_000_000), PriceScale: dec("2000000000000000007"),
		Precision0: one, Precision1: one, Reserve0: dec("2000000000000000000000000"),
		Reserve1: dec("1000000000000000000000000")}
	value0, value1 := ValueBalances(&c)
	solvedD, ok := TryGetD(&Steps{}, &c.Ann, &c.Gamma, &value0, &value1)
	require.True(t, ok)
	for _, d := range []uint256.Int{solvedD, fp.MulU(&solvedD, 2)} {
		c.D = d
		getP := GetPOnCachedD(&c)
		down := fp.FullMulDiv(&getP, &c.PriceScale, wad)
		up := fp.FullMulDivUp(&getP, &c.PriceScale, wad)
		require.Equal(t, fp.AddU(&down, 1), up)
		require.Equal(t, down, WalkEndSpot(&c, true))
		require.Equal(t, up, WalkEndSpot(&c, false))
	}

	// 4·x0·x1 = D² to the unit, away from the balance, where the spot tells which D it was read on: that D is admitted,
	// one unit less is not
	c = State{Ann: ann100, Gamma: u64(10_000_000_000), PriceScale: *wad, D: dec("1200000000000000000"), Precision0: one,
		Precision1: one, Reserve0: dec("400000000000000000"), Reserve1: dec("900000000000000000")}
	under := c
	under.D = dec("1199999999999999999")
	for _, isToken0Out := range []bool{true, false} {
		require.Equal(t, dec("995864350703060380"), WalkEndSpot(&c, isToken0Out))
		require.Equal(t, dec("995864350697587230"), WalkEndSpot(&under, isToken0Out))
	}
}
