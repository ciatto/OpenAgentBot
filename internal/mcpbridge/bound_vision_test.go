package mcpbridge

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundVisionRegistryExactTaskAndRevoke(t *testing.T) {
	b,err:=NewBridge()
	if err!=nil {t.Fatal(err)}
	defer b.Close(context.Background())
	var reg BoundVisionRegistry
	binding:=VisionTaskBinding{Workspace:"workspace",Subject:"subject",Session:"session",Task:"task",Agent:"agent",Channel:"channel",Thread:"thread"}
	var verified atomic.Int32
	verify:=func(context.Context)error{verified.Add(1);return nil}
	approved:=syntheticVisionApproval()
	// Only the fixture verifies registry admission. A worker is not executed.
	if err=reg.Stage(context.Background(),binding,approved,"/synthetic/worker",verify);err!=nil {t.Fatal(err)}
	other:=binding;other.Session="other"
	s,err:=reg.CreateTaskSession(b,SessionOptions{},other)
	if err!=nil {t.Fatal(err)}
	rt,_:=b.lookupRoute("Bearer "+s.Token)
	if _,ok:=rt.catalog.resolve(localVisionTool);ok {t.Fatal("foreign session inherited approval")}
	s.Close()
	if err=reg.Stage(context.Background(),binding,approved,"/synthetic/worker",verify);err==nil {t.Fatal("duplicate approval")}
	reg.Revoke(binding)
	s,err=reg.CreateTaskSession(b,SessionOptions{},binding)
	if err!=nil {t.Fatal(err)}
	rt,_=b.lookupRoute("Bearer "+s.Token)
	if _,ok:=rt.catalog.resolve(localVisionTool);ok {t.Fatal("revoked grant advertised")}
	s.Close()
	if verified.Load()!=2 {t.Fatal("authority not revalidated on registration")}
	approved.ExpiresAt=time.Now().Add(-time.Second)
	if reg.Stage(context.Background(),binding,approved,"/synthetic/worker",verify)==nil {t.Fatal("expired grant accepted")}
	if !strings.Contains(binding.Task,"task") {t.Fatal("fixture")}
}
