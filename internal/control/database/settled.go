package database

// Settled is a subquery for the oldest transaction of this database that was still running when the statement began, or
// the next one if there is none. Everything older has ended, so rows ordered by transaction are complete below it.
//
// A snapshot also lists the transactions of other databases on the same server, and following those would let any of
// them hold back Runtime. They are left out only while their lock proves which database they belong to. A transaction
// that ends in between counts as one of this database, and the next statement corrects that. The result can therefore
// be lower than an earlier one.
const Settled = `(
	SELECT coalesce((
		SELECT running FROM pg_snapshot_xip(pg_current_snapshot()) AS running
		WHERE NOT EXISTS (
			SELECT 1 FROM pg_locks held JOIN pg_stat_activity owner ON owner.pid = held.pid
			WHERE held.locktype = 'transactionid' AND held.mode = 'ExclusiveLock' AND held.granted
				AND held.transactionid::text::bigint = running::text::bigint % 4294967296
				AND owner.datname <> current_database()
		)
		ORDER BY running LIMIT 1
	), pg_snapshot_xmax(pg_current_snapshot()))
)`
