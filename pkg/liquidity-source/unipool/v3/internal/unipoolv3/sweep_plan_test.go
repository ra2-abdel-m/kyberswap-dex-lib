package unipoolv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// On 1,000,000 of the IN coin, 1e24 units, the width of the fast solve is 1e10 units. A positioning input of that much is
// routed whatever the curve; one under it only where the curve prices it, which a curve of a single coin does not.
func TestRoutedInput(t *testing.T) {
	const width = 10_000_000_000
	million := units(1_000_000)
	for _, inCoin := range []uint8{0, 1} {
		ctx := sweepCtx{InCoin: inCoin, OutCoin: 1 - inCoin}
		priced := curve.State{Ann: word(4_000_000), Gamma: word(10_000_000_000_000_000), PriceScale: *fp.WAD,
			Precision0: word(1), Precision1: word(1), Reserve0: million, Reserve1: million}
		unpriced := priced
		if inCoin == 0 {
			unpriced.Reserve1 = word(1)
		} else {
			unpriced.Reserve0 = word(1)
		}
		for _, c := range []struct {
			curve       *curve.State
			netIn, want uint64
		}{
			{&priced, 0, 0},
			{&priced, width - 1, width - 1},
			{&priced, width, width},
			{&unpriced, 0, 0},
			{&unpriced, 1, 0},
			{&unpriced, width - 1, 0},
			{&unpriced, width, width},
			{&unpriced, width + 1, width + 1},
		} {
			got := routedInput(&curve.Steps{}, &ctx, c.curve, uint256.NewInt(c.netIn))
			require.Equal(t, word(c.want), got, "coin %d in, %d", inCoin, c.netIn)
		}
	}
}

// inputToPrice is the input that takes the curve a swap starts on to the spot b, at a price scale of 1.
func inputToPrice(t *testing.T, st *State, isToken0Out bool, b *uint256.Int) uint256.Int {
	x := &call{s: st, now: st.ReadAt.Timestamp, work: &Work{}}
	var ctx sweepCtx
	var p sweepPass
	require.True(t, x.readBasis(isToken0Out, &ctx, &p))
	require.True(t, ctx.Anchored)
	ok, x0, x1 := curve.ReconstructBasis(&curve.Steps{}, &p.Curve, !isToken0Out, b)
	require.True(t, ok)
	if isToken0Out {
		return fp.Sub(&x1, &p.Curve.Reserve1)
	}
	return fp.Sub(&x0, &p.Curve.Reserve0)
}

// A swap that starts at a band anchor and stops inside an order leaves the anchor at that order's price, where the next
// swap that way starts: the order serves it alone, whatever its size, at the order's price.
func TestSwap_AfterALegStopsInsideAnOrder(t *testing.T) {
	one := word(1)
	for _, gamma := range []uint64{1e13, 1e16, 1e17} {
		for tick := int32(1); tick <= 5; tick++ {
			for _, isToken0Out := range []bool{true, false} {
				st := balancedPair(t)
				p := &st.Pair
				p.InvariantDGamma, p.FutureGamma, p.InitialGamma = gamma, gamma, gamma
				side, at := uint8(1), 1+tick
				p.PriceBuy = tickmath.PriceAtTick(1, p.TickGrid)
				if isToken0Out {
					side, at = 0, -1-tick
					p.PriceSell = tickmath.PriceAtTick(-1, p.TickGrid)
				}
				addOrder(st, side, at, units(100_000), false)
				st.Token[side].BalanceOf = fp.Add(&st.Token[side].BalanceOf, new(units(100_000)))

				// the curve's leg to the order, and about half of the order
				b := tickmath.PriceAtTick(at, p.TickGrid)
				toTheOrder := inputToPrice(t, st, isToken0Out, &b)
				half := outToInCeil(isToken0Out, new(units(50_000)), &b, &one, &one)
				first := swapped(t, st, isToken0Out, fp.Add(&toTheOrder, &half))
				require.Equal(t, uint16(1), first.KStar)
				anchor := first.Post.Pair.PriceBuy
				if isToken0Out {
					anchor = first.Post.Pair.PriceSell
				}
				apart, tolerance := fp.Dist(&anchor, &b), word(1e10)
				require.True(t, apart.Lt(&tolerance), "the anchor is %s, the order's price %s", anchor.Dec(), b.Dec())

				for _, out := range []uint64{1, 100, 10_000, 40_000} {
					in := outToInCeil(isToken0Out, new(units(out)), &b, &one, &one)
					next := swapped(t, &first.Post, isToken0Out, in)
					require.Equal(t, first.Post.Token[side].PricingReserve, next.Post.Token[side].PricingReserve)
					require.Equal(t, inToOut(isToken0Out, &in, &b, &one, &one), next.AmountOut)
				}
			}
		}
	}
}
