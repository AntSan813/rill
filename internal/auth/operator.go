package auth

import (
	"context"
	"net"
)

const OperatorID = "operator-claude"

type OperatorPeer struct {
	UID uint32
	GID uint32
	PID int32
}

type operatorPeerKey struct{}
type operatorConnection struct {
	net.Conn
	peer OperatorPeer
}

// Only connections accepted by the protected Unix listener carry this type;
// HTTP headers, cookies and forwarded addresses cannot establish authority.
func OperatorConnContext(ctx context.Context, conn net.Conn) context.Context {
	if conn, ok := conn.(*operatorConnection); ok {
		ctx = context.WithValue(ctx, operatorPeerKey{}, conn.peer)
		return WithPrincipal(ctx, Principal{AccountID: OperatorID, ListenerID: OperatorID, Role: "operator", Handle: "Operator (Claude)"})
	}
	return ctx
}

func OperatorPeerFromContext(ctx context.Context) (OperatorPeer, bool) {
	peer, ok := ctx.Value(operatorPeerKey{}).(OperatorPeer)
	return peer, ok
}

func IsOperator(ctx context.Context) bool {
	_, peer := OperatorPeerFromContext(ctx)
	p, principal := FromContext(ctx)
	return peer && principal && p.Role == "operator" && p.AccountID == OperatorID && p.ListenerID == OperatorID
}
