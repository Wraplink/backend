package dnsregistry

type forwardingHealthState struct {
	Status string
	Failures int
	Successes int
}

// nextForwardingHealth evaluates one fresh observation. The caller must
// reject duplicate or out-of-order observations before invoking it.
func nextForwardingHealth(previous forwardingHealthState, success bool) forwardingHealthState {
	if success {
		count := previous.Successes
		if count < 2 {
			count++
		}
		status := "degraded"
		if previous.Status == "healthy" || count >= 2 {
			status = "healthy"
		} else if previous.Status == "" || previous.Status == "unverified" {
			status = "unverified"
		} else if previous.Status == "unhealthy" {
			status = "unhealthy"
		}
		return forwardingHealthState{Status: status, Successes: count}
	}
	count := previous.Failures
	if count < 3 {
		count++
	}
	status := "degraded"
	if count >= 3 || previous.Status == "unhealthy" {
		status = "unhealthy"
	}
	return forwardingHealthState{Status: status, Failures: count}
}
