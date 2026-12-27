# X51: the stress gate uses up to eight chunks per backend

## What

The stress planner may split a selection into up to eight chunks per backend instead of four. Each chunk keeps its 22-minute runtime budget and 1,100-second planning target. An oversized selection still fails with the complete list, and nothing is sampled.

## Why

The radar command center (G18) changed ten browser tests, eight of them new. Measured, they take about 265 seconds a round unloaded and about 1.8 times that loaded. Ten rounds need about 4,800 seconds, more than four 22-minute chunks hold. Proposal 0008 said to split such a pull request. The owner chose to raise the cap instead (2026-12-27), so a feature's tests can be stressed in one pull request at the cost of more parallel runner minutes.
