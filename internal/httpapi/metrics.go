package httpapi

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// signins counts sign-in steps by method and result: a jump in refusals is
// someone guessing.
var signins = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "hearth_signin_attempts_total", Help: "Sign-in steps by method (password, totp, backup_code, passkey, passkey_2fa) and result (ok, refused).",
}, []string{"method", "result"})
