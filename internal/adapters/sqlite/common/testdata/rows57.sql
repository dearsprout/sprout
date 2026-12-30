INSERT INTO sessions(session_id) VALUES('main');
INSERT INTO agents(agent_id,status) VALUES('root:main','ready');
INSERT INTO work_requests(request_id,root_request_id,request_origin,transcript_surface,root_work_kind) VALUES('work','work','local','main_chat','chat');
INSERT INTO work_items(work_id,request_id,session_id,root_session_id,agent_id,kind,status,preemptibility,source) VALUES('work','work','main','main','root:main','chat','queued','cooperative','local');
INSERT INTO work_submissions(work_id,acceptance_seq,agent_id,conversation_generation,kind,routing_scope,status,submission_json) VALUES('work',1,'root:main',1,'chat','session','accepted','{}');
INSERT INTO work_executions(work_id) VALUES('work');
INSERT INTO prompt_snapshots(snapshot_id,manifest_json) VALUES(lower(hex(zeroblob(32))),'{}');
INSERT INTO work_prompt_bindings VALUES('work',lower(hex(zeroblob(32))));
INSERT INTO jobs(job_id,enabled,schedule_kind,schedule_expression) VALUES('one',0,'once','later'),('two',1,'interval','60');
INSERT INTO job_inputs(rowid,job_id,session_id,body,status,created_by_work_id,summary)
 VALUES(91,'one','main','预定任务','paused','work','保留摘要');
INSERT INTO job_inputs(rowid,job_id,session_id,body,status,title,kind,is_public_research)
 VALUES(205,'two','main','second','scheduled','我的预定任务','followup',1);
INSERT INTO job_run_limits VALUES('one',3);
UPDATE feed_schedule SET enabled=0, revision=13;
INSERT INTO ios_installations(installation_id,token_sha256,alarmkit_authorization) VALUES('phone',hex(zeroblob(32)),'authorized');
INSERT INTO ios_capabilities(installation_id,capability_id,authorization,enabled,snapshot_json)
 VALUES('phone','calendar','authorized',1,'{"enabled":true}');
INSERT INTO ios_notification_settings(installation_id,enabled,os_authorization,device_token) VALUES('phone',1,'authorized',x'ff00');
INSERT INTO permission_website_catalog VALUES(1,0,'{"enabled":false}');
INSERT INTO permission_website_defaults VALUES('rule','https://example.org',1,'1');
INSERT INTO skill_policies(skill_id,enabled,revision) VALUES('skill',1,3);
INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,enabled) VALUES('push','https://example.org/p','{"enabled":true}',1);

INSERT INTO chat_events(event_seq,kind,event_name,transcript_surface,visibility,source)
 VALUES(6,'tool_call','start','main_chat','internal','fixture'),(7,'tool_output','done','main_chat','internal','fixture');
INSERT INTO tool_calls(tool_call_id,event_seq,tool_execution_id,tool_name,status,raw_arguments)
 VALUES(42,6,hex(zeroblob(32)),'file.read','done','{"enabled":true}');
INSERT INTO tool_outputs(tool_output_id,event_seq,tool_execution_id,status,output_text)
 VALUES(65,7,hex(zeroblob(32)),'done','ok');
INSERT INTO context_items(context_item_id,agent_id,event_seq,kind,tool_call_id,tool_output_id)
 VALUES(81,'a',6,'tool_call',42,NULL),(95,'a',7,'tool_output',NULL,65);
INSERT INTO ideas(idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,created_at)
 VALUES('idea','main','key','{}','{}','{}','[1]',utc_now());
INSERT INTO idea_reconciliations(reconciliation_id,idea_id,work_id,previous_revision,contract_sha256,original_local_sha256,effective_local_json,decision_json,review_json)
 VALUES(77,'idea','work',4,hex(zeroblob(32)),hex(zeroblob(32)),'{}','{}','{}');
UPDATE sqlite_sequence SET seq=seq+1200 WHERE name IN ('tool_calls','tool_outputs','context_items','idea_reconciliations');
INSERT INTO mailbox_settings(singleton,settings_json,credential_key,revision,status,uid_validity,next_uid)
 VALUES(1,'{"revision":"keep"}','key','00112233445566778899aabbccddeeff','active',1,4);
INSERT INTO voice_incoming_calls(incoming_id,session_id,work_id,effect_id,reason,content,status,expires_at)
 VALUES('incoming','main','work','effect','reason','来电正文','ringing',utc_now());
INSERT INTO voice_transcripts(call_id,session_id,context_json) VALUES('call','main','{}');
INSERT INTO voice_tasks(call_id,tool_call_id,task,work_id) VALUES('call','string-id','test','work');

INSERT INTO retired_sessions(session_id) VALUES('gone');
INSERT INTO feed_post_tombstones(post_id) VALUES('intro-welcome');
INSERT INTO work_inputs(request_id,work_id,text) VALUES('input','work','text');
INSERT INTO stickers(sticker_id,title,description,is_favorite,created_by,media_type,width,height,is_animated,content_sha256,is_describing)
 VALUES(hex(zeroblob(16)),'sticker','description',1,'user','image/png',2,2,0,hex(zeroblob(32)),0);
INSERT INTO input_stickers VALUES('input',hex(zeroblob(16)),'original');
INSERT INTO avatar_state(rowid,singleton,active_asset_stem,image_path,chat_theme_color,revision)
 VALUES(47,1,'active','avatar.png','#abcdef',7);
INSERT INTO avatar_working_state(singleton,image_path) VALUES(1,'working.png');
INSERT INTO approvals(approval_id,session_id,work_id,action_key,action_sha256,action_name,origin,summary,category,scope_id,expires_at)
 VALUES('approval','main','work','k',hex(zeroblob(32)),'process.exec','local','check','exec','exec',utc_now());
INSERT INTO approval_summaries(approval_id,attempt_count,lease_token) VALUES('approval',2,'lease');
INSERT INTO session_resources(session_id,kind,resource_id,data_json)
 VALUES('main','hook','watch-id','{"id":"watch-id","match":"hook","notification":"预定任务"}'),
 ('main','other','other','{"kind":"hook"}');

INSERT INTO goal_deletions VALUES('main','gone-goal',7,'assistant_tracking');
INSERT INTO chat_events(event_seq,kind,event_name,transcript_surface,visibility,source)
 VALUES(11,'message','message.created','main_chat','visible','fixture');
INSERT INTO session_events VALUES('main',11);
INSERT INTO messages(message_id,event_seq,role) VALUES('withdrawn',11,'user');
INSERT INTO message_deletions(session_id,event_seq) VALUES('main',11);
