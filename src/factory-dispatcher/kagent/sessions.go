package kagent

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// kagent's SessionService is not published as a Go module, so the few messages
// the Runtime needs are declared here with the field numbers the controller
// serves (read from kagent/api/v1/sessions.proto in the 1.0.0-alpha16 CLI).
// Fields the Runtime does not use are skipped on decode.
const (
	svcCreateSession = "/kagent.api.v1.SessionService/CreateSession"
	svcGetSession    = "/kagent.api.v1.SessionService/GetSession"
	svcDeleteSession = "/kagent.api.v1.SessionService/DeleteSession"
)

var sessionMessages = func() map[string]protoreflect.MessageDescriptor {
	str, msg := descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	field := func(name string, num int32, typ descriptorpb.FieldDescriptorProto_Type, typeName string) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{
			Name: proto.String(name), Number: proto.Int32(num), Type: typ.Enum(),
			Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		}
		if typeName != "" {
			f.TypeName = proto.String(".kagent.api.v1." + typeName)
		}
		return f
	}
	m := func(name string, fields ...*descriptorpb.FieldDescriptorProto) *descriptorpb.DescriptorProto {
		return &descriptorpb.DescriptorProto{Name: proto.String(name), Field: fields}
	}
	fd, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:    proto.String("kagent/api/v1/sessions_subset.proto"),
		Package: proto.String("kagent.api.v1"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			m("ResourceReference", field("namespace", 1, str, ""), field("name", 2, str, "")),
			m("Session", field("id", 1, str, ""), field("context_id", 14, str, ""), field("agent", 15, msg, "ResourceReference")),
			m("CreateSessionRequest", field("request_id", 3, str, ""), field("name", 4, str, ""), field("agent", 5, msg, "ResourceReference")),
			m("CreateSessionResponse", field("session", 1, msg, "Session")),
			m("GetSessionRequest", field("session_id", 1, str, "")),
			m("GetSessionResponse", field("session", 1, msg, "Session")),
			m("DeleteSessionRequest", field("session_id", 1, str, "")),
			m("DeleteSessionResponse", field("session", 1, msg, "Session")),
		},
	}, nil)
	if err != nil {
		panic(err)
	}
	out := map[string]protoreflect.MessageDescriptor{}
	for i := 0; i < fd.Messages().Len(); i++ {
		md := fd.Messages().Get(i)
		out[string(md.Name())] = md
	}
	return out
}()

func newSessionMsg(name string) *dynamicpb.Message {
	return dynamicpb.NewMessage(sessionMessages[name])
}

func getString(m protoreflect.Message, field string) string {
	return m.Get(m.Descriptor().Fields().ByName(protoreflect.Name(field))).String()
}

func setString(m protoreflect.Message, field, v string) {
	m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(field)), protoreflect.ValueOfString(v))
}

func getMessage(m protoreflect.Message, field string) protoreflect.Message {
	return m.Get(m.Descriptor().Fields().ByName(protoreflect.Name(field))).Message()
}

// session is the part of a kagent Session the Runtime reads.
type session struct {
	ID, ContextID, AgentNamespace, AgentName string
}

func sessionFrom(m protoreflect.Message) session {
	agent := getMessage(m, "agent")
	return session{
		ID: getString(m, "id"), ContextID: getString(m, "context_id"),
		AgentNamespace: getString(agent, "namespace"), AgentName: getString(agent, "name"),
	}
}

// createSession creates a Session on an agent. requestID makes it idempotent:
// the same id returns the Session it created the first time.
func createSession(ctx context.Context, conn grpc.ClientConnInterface, namespace, agent, requestID, name string) (session, error) {
	req := newSessionMsg("CreateSessionRequest")
	setString(req, "request_id", requestID)
	setString(req, "name", name)
	agentRef := dynamicpb.NewMessage(sessionMessages["ResourceReference"])
	setString(agentRef, "namespace", namespace)
	setString(agentRef, "name", agent)
	req.Set(req.Descriptor().Fields().ByName("agent"), protoreflect.ValueOfMessage(agentRef))
	resp := newSessionMsg("CreateSessionResponse")
	if err := conn.Invoke(ctx, svcCreateSession, req, resp); err != nil {
		return session{}, fmt.Errorf("create session: %w", err)
	}
	return sessionFrom(getMessage(resp, "session")), nil
}

func getSession(ctx context.Context, conn grpc.ClientConnInterface, id string) (session, error) {
	req := newSessionMsg("GetSessionRequest")
	setString(req, "session_id", id)
	resp := newSessionMsg("GetSessionResponse")
	if err := conn.Invoke(ctx, svcGetSession, req, resp); err != nil {
		return session{}, fmt.Errorf("get session %s: %w", id, err)
	}
	return sessionFrom(getMessage(resp, "session")), nil
}

func valueOfMessage(m protoreflect.ProtoMessage) protoreflect.Value {
	return protoreflect.ValueOfMessage(m.ProtoReflect())
}

// deleteSession deletes a Session. One that is already gone is not an error.
func deleteSession(ctx context.Context, conn grpc.ClientConnInterface, id string) error {
	req := newSessionMsg("DeleteSessionRequest")
	setString(req, "session_id", id)
	resp := newSessionMsg("DeleteSessionResponse")
	err := conn.Invoke(ctx, svcDeleteSession, req, resp)
	if status.Code(err) == codes.NotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete session %s: %w", id, err)
	}
	return nil
}
