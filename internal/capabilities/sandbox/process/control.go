package process

func IsControl(name string) bool {
	switch name {
	case "process.list", "process.read_log", "process.poll", "process.write", "process.send_keys", "process.kill", "process.clear":
		return true
	}
	return false
}
