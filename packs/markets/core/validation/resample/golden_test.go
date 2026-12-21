package resample_test

// Golden index sequences for TestIndicesRegression (seed 2024, n = 12, block
// length 4). They were produced by an independent transcription of the
// generator and the two schemes in another language, not by this
// implementation: the generator itself is pinned by its known-answer tests, so
// a change here means the resampling algorithm changed.
var (
	goldenCircular   = []int{0, 1, 2, 3, 9, 10, 11, 0, 0, 1, 2, 3}
	goldenStationary = []int{0, 1, 1, 2, 4, 5, 6, 8, 9, 10, 11, 0}
)
