package unipoolv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// A lent order of principal 800 is worth 1,000. Its delivery cap is the lent budget, whatever the front budget, and the
// front only funds its growth: the surplus and the front fund 150 of its 200, so 750 of it.
func TestLentDeliveryCap(t *testing.T) {
	n := uint256.NewInt
	bucket := ExecBucket{OrderYieldPrincipalNorm: *n(800)}
	o := orderFill{YieldValue: *n(1_000), Combined: *n(1_000)}
	for _, c := range []struct{ lent, surplus, front, want uint64 }{
		{lent: 600, surplus: 0, front: 300, want: 600},
		{lent: 600, surplus: 200, front: 0, want: 600},
		{lent: 600, surplus: 50, front: 100, want: 600},
		{lent: 800, surplus: 50, front: 100, want: 750},
		{lent: 0, surplus: 0, front: 300, want: 0},
	} {
		p := sweepPass{LentBudget: *n(c.lent), SurplusBudget: *n(c.surplus), FrontBudget: *n(c.front),
			CapacityBudget: fp.MaxUint256}
		deliveryCap := lentDeliveryCap(&bucket, &o, &p, fp.RAY)
		require.Equal(t, c.want, deliveryCap.Uint64(), "%+v", c)
	}
}

// Half of that order delivers 500, of which 100 are growth: 30 out of the surplus and 50 fronted. The whole 500 leave the
// lent budget, the fronted growth included. A non-lent fill leaves its own budget whole, and no other.
func TestConsumeFillBudgets_WholeDelivery(t *testing.T) {
	n := uint256.NewInt
	pass := sweepPass{LentBudget: *n(600), DeadBudget: *n(700), SurplusBudget: *n(30), FrontBudget: *n(50),
		CapacityBudget: fp.MaxUint256}
	bucket := ExecBucket{OrderYieldPrincipalNorm: *n(800), RemainingFactor: *fp.RAY}

	p := pass
	o := orderFill{YieldValue: *n(1_000), YieldFilled: *n(500), FilledInput: *n(500)}
	custodyDebit, principal, booked, paid := consumeFillBudgets(&bucket, &o, &p, true)
	require.Equal(t, []uint256.Int{*n(400), *n(400), *n(100), *n(100)},
		[]uint256.Int{custodyDebit, principal, booked, paid})
	require.Equal(t, sweepPass{LentBudget: *n(100), DeadBudget: *n(700), CapacityBudget: fp.MaxUint256}, p)

	p = pass
	o = orderFill{FixedFilled: *n(500), FilledInput: *n(500)}
	consumeFillBudgets(&bucket, &o, &p, false)
	want := pass
	want.DeadBudget = *n(200)
	require.Equal(t, want, p)
}

// shortSide is a pair whose token0 side holds less than its claims: its cash is the 200,000 of a non-lent order far below
// the price plus lentBudget. Lent orders are worth 1.25 times their principal, and the borrowers of a loan far from
// liquidation owe 60,000 of interest, so the side can front its whole lent budget.
func shortSide(t *testing.T, lentBudget uint64, walls ...ExecTick) *State {
	st := balancedPair(t)
	token := &st.Token[0]
	token.SupplyIndex = percentRay(125)
	token.ReserveShares, token.TotalSupplyShares = units(800_000), units(800_000)
	addOrder(st, 0, -5_000, units(200_000), false)
	for _, w := range walls {
		addOrder(st, 0, w.Tick, w.Lent.Bucket.RestingShares, true)
	}
	loan := TickData{ScaledDebt: units(300_000), Amount: units(300_000), Collateral: units(900_000)}
	st.Loans[0] = LoanGrid{{Tick: 100_000, Data: loan}}
	token.InterestMultiplier, token.ScaledBorrow, token.TotalBorrowed = percentRay(120), loan.ScaledDebt, loan.Amount
	st.Token[1].CollateralBalance = loan.Collateral
	st.Token[1].BalanceOf = fp.Add(&st.Token[1].BalanceOf, &loan.Collateral)
	token.BalanceOf = units(200_000 + lentBudget)

	x := &call{s: st, now: st.ReadAt.Timestamp, work: &Work{}}
	_, lent, surplus, front, _, _ := x.sweepBudgets(0)
	want := units(lentBudget)
	require.Equal(t, want, lent)
	require.Equal(t, want, front)
	require.True(t, surplus.IsZero())
	return st
}

// lentWall is a lent order of principal at tick, for shortSide.
func lentWall(tick int32, principal uint64) ExecTick {
	return ExecTick{Tick: tick, Lent: SubBucket{Bucket: ExecBucket{RestingShares: units(principal)}}}
}

// The lent orders of one swap deliver the lent budget and no more, whether they rest at the price or past it: the cash
// of the non-lent order stays. Only the curve's leg may draw on it.
func TestSwap_LentOrdersDeliverTheLentBudget(t *testing.T) {
	for _, c := range []struct {
		name   string
		budget uint64
		walls  []ExecTick
	}{
		{"one order at the price", 50_000, []ExecTick{lentWall(0, 100_000)}},
		{"one order under the price", 50_000, []ExecTick{lentWall(-1, 100_000)}},
		{"two orders from the price", 40_000, []ExecTick{lentWall(0, 20_000), lentWall(1, 20_000)}},
		{"two orders under the price", 40_000, []ExecTick{lentWall(-2, 20_000), lentWall(-1, 20_000)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := shortSide(t, c.budget, c.walls...)
			res := swapped(t, st, true, units(100_000))
			fromTheCurve := fp.Sub(&st.Token[0].PricingReserve, &res.Post.Token[0].PricingReserve)
			fromTheOrders := fp.Sub(&res.AmountOut, &fromTheCurve)
			require.Equal(t, units(c.budget), fromTheOrders)
		})
	}

	// the order alone serves a swap of its budget at the price of 1
	st := shortSide(t, 50_000, lentWall(0, 100_000))
	res := swapped(t, st, true, units(50_000))
	require.Equal(t, units(50_000), res.AmountOut)
	require.Equal(t, units(200_000), res.Post.Token[0].BalanceOf)
}
