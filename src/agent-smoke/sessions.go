package main

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// kagent's SessionService is gRPC only and not published as a Go module, so
// the few messages used here are declared with the field numbers of
// kagent/api/v1/sessions.proto (1.0.0-alpha16), as in
// src/factory-dispatcher/kagent/sessions.go.
const (
	svcCreateSession = "/kagent.api.v1.SessionService/CreateSession"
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
		Name:    proto.String("kagent/api/v1/sessions_smoke_subset.proto"),
		Package: proto.String("kagent.api.v1"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			m("ResourceReference", field("namespace", 1, str, ""), field("name", 2, str, "")),
			m("Session", field("id", 1, str, "")),
			m("CreateSessionRequest", field("request_id", 3, str, ""), field("name", 4, str, ""), field("agent", 5, msg, "ResourceReference")),
			m("CreateSessionResponse", field("session", 1, msg, "Session")),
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

func newMsg(name string) *dynamicpb.Message { return dynamicpb.NewMessage(sessionMessages[name]) }

func setString(m protoreflect.Message, field, v string) {
	m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(field)), protoreflect.ValueOfString(v))
}

type sessionClient struct {
	conn   *grpc.ClientConn
	userID string
}

func newSessionClient(addr, userID string) (*sessionClient, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	return &sessionClient{conn: conn, userID: userID}, nil
}

func (s *sessionClient) Close() error { return s.conn.Close() }

func (s *sessionClient) ctx(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "x-user-id", s.userID)
}

func (s *sessionClient) Create(ctx context.Context, namespace, agent, requestID string) (string, error) {
	req := newMsg("CreateSessionRequest")
	setString(req, "request_id", requestID)
	setString(req, "name", "smoke check")
	ref := newMsg("ResourceReference")
	setString(ref, "namespace", namespace)
	setString(ref, "name", agent)
	req.Set(req.Descriptor().Fields().ByName("agent"), protoreflect.ValueOfMessage(ref))
	resp := newMsg("CreateSessionResponse")
	// request_id makes a retried create return the same Session.
	err := retryUnavailable(ctx, func() error { return s.conn.Invoke(s.ctx(ctx), svcCreateSession, req, resp) })
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	sess := resp.Get(resp.Descriptor().Fields().ByName("session")).Message()
	id := sess.Get(sess.Descriptor().Fields().ByName("id")).String()
	if id == "" {
		return "", fmt.Errorf("create session: no id returned")
	}
	return id, nil
}

// Delete deletes a Session. kagent answers Unavailable or FailedPrecondition
// ("lifecycle work is not yet settled") while the Session's sandbox is busy,
// so those are retried; one already gone is not an error.
func (s *sessionClient) Delete(ctx context.Context, id string) error {
	req := newMsg("DeleteSessionRequest")
	setString(req, "session_id", id)
	resp := newMsg("DeleteSessionResponse")
	err := retryUnavailable(ctx, func() error {
		err := s.conn.Invoke(s.ctx(ctx), svcDeleteSession, req, resp)
		if status.Code(err) == codes.FailedPrecondition {
			return status.Error(codes.Unavailable, status.Convert(err).Message())
		}
		return err
	})
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func retryUnavailable(ctx context.Context, call func() error) error {
	for {
		err := call()
		if status.Code(err) != codes.Unavailable {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(2 * time.Second):
		}
	}
}
