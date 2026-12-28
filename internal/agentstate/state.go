package agentstate

type State struct {
	ServerID              int64
	AppliedRevision       int64
	AppliedGeneration     string
	TrafficBatchSeq       int64
	DeviceBatchSeq        int64
	VisitBatchSeq         int64
	AppliedDetectionEpoch int64
	// AppliedDetectionGeneration identifies the heartbeat generation that
	// AppliedDetectionEpoch belongs to.
	AppliedDetectionGeneration string
}
