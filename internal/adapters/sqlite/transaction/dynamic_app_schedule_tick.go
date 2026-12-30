package transaction

const ScheduleUsesPublicSearch = `EXISTS(SELECT 1 FROM json_each(pub.definition_json,'$.capabilities') c, json_each(c.value,'$.uses') u WHERE c.value->>'action'=ds.action_name AND u.value IN ('search','fetch'))`
const ScheduleUsesCapabilities = `EXISTS(SELECT 1 FROM json_each(pub.definition_json,'$.capabilities') c, json_each(c.value,'$.uses') u WHERE c.value->>'action'=ds.action_name AND u.value<>'task')`
