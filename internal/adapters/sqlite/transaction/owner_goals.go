package transaction

const OwnerGoalEvents = `
	FROM chat_events e JOIN active_session_events se USING(event_seq)
	WHERE e.event_name='goal.updated' AND e.visibility='visible'`
