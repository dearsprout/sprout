package transaction

const ScheduledRunCount = `SELECT count(*) FROM job_runs sr WHERE sr.trigger_kind='scheduled' AND sr.job_id=`
