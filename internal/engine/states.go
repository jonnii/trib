package engine

type StageState string

const (
	StageStatePassed   StageState = "passed"
	StageStateWaiting  StageState = "waiting"
	StageStateChecking StageState = "checking"
	StageStateFailed   StageState = "failed"
	StageStateStuck    StageState = "stuck"
	StageStateQuiet    StageState = "quiet"
)

func StageStates() []StageState {
	return []StageState{StageStatePassed, StageStateWaiting, StageStateChecking, StageStateFailed, StageStateStuck, StageStateQuiet}
}

type QueueState string

const (
	QueueStateWaiting  QueueState = "waiting"
	QueueStateHeld     QueueState = "held"
	QueueStateChecking QueueState = "checking"
	QueueStateReturned QueueState = "returned"
)

func QueueStates() []QueueState {
	return []QueueState{QueueStateWaiting, QueueStateHeld, QueueStateChecking, QueueStateReturned}
}

type CheckState string

const (
	CheckStateWaiting CheckState = "waiting"
	CheckStateRunning CheckState = "running"
	CheckStatePassed  CheckState = "passed"
	CheckStateFailed  CheckState = "failed"
)

type WorkerState string

const (
	WorkerStateOnline   WorkerState = "online"
	WorkerStateChecking WorkerState = "checking"
	WorkerStateQuiet    WorkerState = "quiet"
)
