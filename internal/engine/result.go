package engine

// PendingError means the caller stopped waiting while work continues.
type PendingError string

func (e PendingError) Error() string { return string(e) }

// RejectionError means a check or request received a negative answer.
type RejectionError string

func (e RejectionError) Error() string { return string(e) }
