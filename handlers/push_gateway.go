package handlers

import (
	"strings"

	"github.com/CarlSinclair/csuit-libs/pushgw"
	"tvt/auth"
)

const pushGatewayPath = "/push/gw"

// pushGateway keeps notifications for phones without a push service of their own.
var pushGateway = pushgw.New(pushGatewayPath, auth.ClientIP)

// isPushGateway tells the gateway's addresses, which have their own keys and
// limits: phones wait on them and the push sender posts to them, signed out.
func isPushGateway(p string) bool { return strings.HasPrefix(p, pushGatewayPath+"/") }
