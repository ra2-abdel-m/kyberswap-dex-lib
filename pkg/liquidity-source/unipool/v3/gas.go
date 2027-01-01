package unipoolv3

import (
	"math"
	"slices"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas a swapWithHint call adds to a route by the work the swap counts on the path the pair takes with
// the hint the route sends. It is fitted on the gas the pair's code pays through a route contract on states of three
// pairs, by least squared relative error with an over-estimate weighing twice an under-estimate, the routes that pull
// each input just before its swap weighing four times those that pull every input first.
type gasModel struct {
	base, logWalls, tickLiquidation, curveRead, spotRead, dynamicFee, collected, plan, boundary float64
	fill, freshFill, newtonStep, fastPoint, flip, newSlotFlip                                   float64

	// warmWall is what a later swap of the transaction adds for each wall it writes that an earlier swap wrote, up to
	// maxWarmWalls, and firstWarmWall what it adds once more when it writes any of them.
	warmWall, firstWarmWall float64
}

var (
	gasUnhinted = gasModel{base: 204_496, logWalls: 44_526, tickLiquidation: 29_747, curveRead: 26_078,
		spotRead: -11_887, dynamicFee: 8_943, collected: 995, plan: 16_927, boundary: 48_587, fill: 66_755,
		freshFill: 29_998, newtonStep: 2_592, fastPoint: 5_029, flip: 12_686, newSlotFlip: 8_902,
		warmWall: -83_313, firstWarmWall: 28_359}
	gasHinted = gasModel{base: 324_261, tickLiquidation: 34_811, curveRead: 17_938, spotRead: -1_271,
		dynamicFee: 14_018, collected: 3_661, boundary: 42_247, fill: 41_813, freshFill: -17_556, newtonStep: 2_394,
		fastPoint: 5_194, flip: 27_724, newSlotFlip: 23_174, warmWall: -21_776, firstWarmWall: -37_888}
)

// accrualGas is what the interest accrual adds to either model's gas, fitted with them: once when any side's interest
// accrued, and each side whose interest accrued.
var accrualGas = struct{ once, side float64 }{once: -5_127, side: 20_072}

// planGas is what planning a liquidation adds to either model's gas besides the ticks it settles: pricedTick for each
// loan tick the plan prices, settled or not, and warmTick for each of them an earlier swap of the transaction priced
// and left open, whose four slots are warm. A swap that commits adds commit, or laterCommit on a later swap, which
// finds the words it writes warm; one whose walks settle nothing adds idleWalk. commit is fitted with the models; the
// others, with them held, on swaps that plan again what an earlier one left or meet a refused plan, on 92 states
// between the same pairs' tokens.
var planGas = struct{ pricedTick, warmTick, commit, laterCommit, idleWalk float64 }{pricedTick: 12_701,
	warmTick: -8_000, commit: 72_162, laterCommit: 32_996, idleWalk: 18_700}

// feeGas is what the fee pots add, measured on the pair's frame: each protocol cut of the interest an accrual books,
// each of those cuts that writes its side's fee word from zero, and the FeeSync event the pair emits once when the
// swap marked the pots.
var feeGas = struct{ cut, newPot, sync float64 }{cut: 3_457, newPot: 17_100, sync: 6_118}

// laterGas is what a later swap of the transaction on the pair adds to its model's gas, besides the walls the earlier
// swaps left warm: base for the rest of the storage they left warm, and newWay when none of them swapped this way.
var laterGas = struct{ base, newWay float64 }{base: -159_742, newWay: 12_252}

// curveWriteGas is what either model adds for the curve words the swap rewrites, fitted with them: the price scale
// when the swap moves it, and each of the band's buy and sell prices it moves.
var curveWriteGas = struct{ priceScale, bandWord float64 }{priceScale: 8_262, bandWord: 2_427}

// maxWarmWalls is the most warm walls the traced later swaps wrote: the discount per warm wall stops there.
const maxWarmWalls = 20

// minHint is the fewest walls a hint saves gas for: below it, checking the hint costs more than the search it spares.
const minHint = 2

// executorGas is what the executor spends on a hop around the pair's call.
const executorGas = 15_674

// txSeen is what the route's earlier swaps on the pair did in the transaction, which the gas of its next swaps
// depends on.
type txSeen struct {
	swapped [2]bool    // the ways it swapped, by the OUT token's index
	walls   []sdk.Wall // the walls it wrote; appended to a copy, as clones share it
	priced  uint32     // the loan ticks its liquidation plans priced and left open
}

// add records the swap of info, whose walks settle only ticks its plan priced.
func (t *txSeen) add(info *SwapInfo) {
	t.swapped[info.out] = true
	t.walls = append(t.walls[:len(t.walls):len(t.walls)], info.walls...)
	t.priced = max(t.priced, info.priced) - info.settled
}

// swapGas is the hint to pass to the swap res on st, 0 for none, and the hop's gas with it: the work of the path the
// pair takes with that hint. res is SwapExactInCounted's with minHint; tx is what the transaction did on the pair before,
// tokens the gas skew of the pair's two tokens (nil for none) and out the OUT token's index.
func swapGas(st *sdk.State, tx *txSeen, tokens *[2][2]int64, out uint8, res *sdk.SwapResult) (gas int64, kStar uint16) {
	m, w := &gasUnhinted, &res.Work
	if res.HintCounted {
		// the hinted swap returns what the unhinted one returns (the tests check it on every recorded swap); a hint whose
		// path could not be counted is not sent
		m, w, kStar = &gasHinted, &res.HintWork, res.KStar
	}
	later := st.Tx.SpotCache.Key.Set
	g := m.base + m.logWalls*math.Log2(float64(res.KStar)+1) + m.tickLiquidation*float64(w.TickLiquidations) +
		m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) + m.dynamicFee*float64(w.DynamicFees) +
		m.collected*float64(w.Collected) + m.plan*float64(w.Plans) + m.boundary*float64(w.Boundaries) +
		m.fill*float64(w.Fills) + m.freshFill*float64(w.FreshFills) + m.newtonStep*float64(w.CurveSteps.Newton) +
		m.fastPoint*float64(w.CurveSteps.Fast) + m.flip*float64(w.Flips) + m.newSlotFlip*float64(w.NewSlotFlips) +
		accrualGas.side*float64(w.Accruals) + planGas.pricedTick*float64(w.PricedTicks) +
		planGas.warmTick*float64(min(w.PricedTicks, tx.priced)) +
		feeGas.cut*float64(w.InterestCuts) + feeGas.newPot*float64(w.NewPotCuts)
	if w.Accruals > 0 {
		g += accrualGas.once
	}
	if w.Commits > 0 {
		if later {
			g += planGas.laterCommit
		} else {
			g += planGas.commit
		}
	} else if w.IdleWalks > 0 {
		g += planGas.idleWalk
	}
	if w.FeeSyncs > 0 {
		g += feeGas.sync
	}
	pre, post := &st.Pair, &res.Post.Pair
	if !post.PriceScale.Eq(&pre.PriceScale) {
		g += curveWriteGas.priceScale
	}
	if !post.PriceBuy.Eq(&pre.PriceBuy) {
		g += curveWriteGas.bandWord
	}
	if !post.PriceSell.Eq(&pre.PriceSell) {
		g += curveWriteGas.bandWord
	}
	g += skew(tokens, out, later)
	if later {
		g += laterGas.base
		if !tx.swapped[out] {
			g += laterGas.newWay
		}
		var warm float64
		for _, wall := range w.Walls {
			if wall.Grid == out && slices.Contains(tx.walls, wall) {
				warm++
			}
		}
		if warm > 0 {
			g += m.firstWarmWall + m.warmWall*min(warm, maxWarmWalls)
		}
	}
	return executorGas + int64(g), kStar
}

// skew is half the gas skew of the OUT token less half that of the IN token, on a first or a later swap; 0 when the
// pair's tokens have none.
func skew(tokens *[2][2]int64, out uint8, later bool) float64 {
	if tokens == nil {
		return 0
	}
	k := 0
	if later {
		k = 1
	}
	return float64(tokens[out][k]-tokens[1-out][k]) / 2
}
