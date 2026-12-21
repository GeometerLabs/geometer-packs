package monitor

// Internal functions the external tests check against published values.
var (
	StudentTCDF       = studentTCDF
	StudentTQuantile  = studentTQuantile
	RegIncBeta        = regIncBeta
	LogNormCDF        = logNormCDF
	BinomialUpperTail = binomialUpperTail
	BinomialMissBound = binomialMissBound
	ConformalQuantile = conformalQuantile
)

// ClusteredStat is the decision-clustered summary behind the cost and
// fidelity statistics.
var ClusteredStat = clusteredStat
