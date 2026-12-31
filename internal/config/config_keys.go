package config

// configurationKeys maps public environment/CLI keys to canonical YAML settings.
// File settings never accept environment spellings as aliases.
var configurationKeys = map[string]string{
	"SPROUT_APNS_ENVIRONMENT":                   "apns_environment",
	"SPROUT_APNS_KEY_FILE":                      "apns_key_file",
	"SPROUT_APNS_KEY_ID":                        "apns_key_id",
	"SPROUT_APNS_TEAM_ID":                       "apns_team_id",
	"SPROUT_APNS_TOPIC":                         "apns_topic",
	"SPROUT_BROWSER":                            "browser",
	"SPROUT_BROWSER_USER_AGENT":                 "browser_user_agent",
	"SPROUT_CACHE_DIR":                          "cache_dir",
	"SPROUT_CONNECTOR_SYNC_ACCOUNTS":            "connector_sync_accounts",
	"SPROUT_DATABASE_PATH":                      "database_path",
	"SPROUT_FEED_SYSTEM":                        "feed_system",
	"SPROUT_CONNECTORS_APP_ID":                  "connectors_app_id",
	"SPROUT_CONNECTORS_DATA_CLASS_ADAPTERS":     "connectors_data_class_adapters",
	"SPROUT_CONNECTORS_DIR":                     "connectors_dir",
	"SPROUT_CONNECTORS_EXECUTOR":                "connectors_executor",
	"SPROUT_CONNECTORS_ORIGIN":                  "connectors_origin",
	"SPROUT_CONNECTORS_RESPONSE_GUARD_EXECUTOR": "connectors_response_guard_executor",
	"SPROUT_CONNECTORS_TOKEN":                   "connectors_token",
	"SPROUT_SENTINEL_ORIGIN":                    "sentinel_origin",
	"SPROUT_SENTINEL_TOKEN":                     "sentinel_token",
	"SPROUT_AUTH":                               "auth",
	"SPROUT_HTTPS":                              "https",
	"SPROUT_LISTEN":                             "listen",
	"SPROUT_NETWORK_DNS":                        "network_dns",
	"SPROUT_NETWORK_MODE":                       "network_mode",
	"SPROUT_NETWORK_PROXY":                      "network_proxy",

	"SPROUT_SKILLS_DIR":                 "skills_dir",
	"SPROUT_WEB_PUSH_VAPID_PRIVATE_KEY": "web_push_vapid_private_key",
	"SPROUT_WEB_PUSH_VAPID_SUBJECT":     "web_push_vapid_subject",
	"SPROUT_WORKSPACE_DIR":              "workspace_dir",
}

func validFileSetting(key string) bool {
	for _, name := range configurationKeys {
		if key == name {
			return true
		}
	}
	return false
}
