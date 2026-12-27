# X52: the stress planner groups a package's runs into the chunks that build it

## What

The planner places each repetition in a chunk that already builds its package and tags when it fits the 1,100-second target there; otherwise in the fitting chunk that ends cheapest; otherwise in the cheapest chunk.

## Why

It used to put each repetition in the cheapest chunk, which spread every package over every chunk. Each chunk then paid the 120-second build allowance once per package: with five packages that is 600 of its 1,100 seconds. The radar command center's selection (five packages, ten browser tests, 27 Go tests) failed as larger than eight chunks; grouped, it plans into six. A test with that selection's shape and estimates pins it.
