package postgres

// Keep the keys shared with older replicas. Each scan takes its transaction
// lock on the same pooled session as the query. Subsequent delivery uses
// per-instance locks and rechecks each candidate before applying effects.
const (
	timerSweeperLockKey int64 = 0x6C756F6E_676C7473
	housekeeperLockKey  int64 = 0x6C756F6E_67686B70
	leaseSweeperLockKey int64 = 0x6C756F6E_676C7331
)
