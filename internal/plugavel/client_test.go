package plugavel

import (
 "context"
 "errors"
 "io"
 "net/http"
 "strings"
 "testing"
)

type roundTripFunc func(*http.Request) (*http.Response,error)
func (f roundTripFunc) RoundTrip(r *http.Request)(*http.Response,error){ return f(r) }
func reply(status int,body string)*http.Response{ return &http.Response{StatusCode:status,Body:io.NopCloser(strings.NewReader(body)),Header:make(http.Header)} }

func TestFixedRouterRoutes(t *testing.T) {
 c:=newClient(roundTripFunc(func(r *http.Request)(*http.Response,error){
  if r.Header.Get("Authorization")!="Bearer test-token"{t.Fatal("missing authorization")}
  switch r.Method+" "+r.URL.String() {
  case "GET "+modelsURL:return reply(200,`{"data":[{"id":"test/model"}]}`),nil
  case "POST "+completionURL:return reply(200,`{"choices":[{"message":{"content":"provider response"}}]}`),nil
  case "POST "+mcpURL:
   b,_:=io.ReadAll(r.Body)
   if !strings.Contains(string(b),`"method":"tools/call"`)||!strings.Contains(string(b),`"name":"plugavel.gateway_status"`){t.Fatal("incorrect MCP method or tool")}
   return reply(200,`{"jsonrpc":"2.0","id":"agentbot-gateway-status","result":{"content":[{"type":"text","text":"ready"}]}}`),nil
  default:t.Fatalf("unexpected destination or method: %s",r.URL);return nil,nil
  }
 }))
 ctx:=context.Background()
 if models,err:=c.Models(ctx,"test-token");err!=nil||len(models)!=1{t.Fatalf("models: %v",err)}
 if s,err:=c.Complete(ctx,"test-token","test/model",[]Message{{"user","test"}});err!=nil||s!="provider response"{t.Fatalf("completion: %v",err)}
 if _,err:=c.GatewayStatus(ctx,"test-token");err!=nil{t.Fatalf("MCP: %v",err)}
}

func TestRefusesRedirectAndMissingCredential(t *testing.T) {
 calls:=0
 c:=newClient(roundTripFunc(func(*http.Request)(*http.Response,error){
  calls++
  r:=reply(302,"")
  r.Header.Set("Location","https://not-the-router.example/credential")
  return r,nil
 }))
 if _,err:=c.Models(context.Background(),"");!errors.Is(err,ErrNoCredential)||calls!=0{t.Fatal("missing credential did not fail locally")}
 _,err:=c.Models(context.Background(),"test-token")
 var status StatusError
 if !errors.As(err,&status)||status.Status!=302||calls!=1{t.Fatal("redirect followed or misclassified")}
}

func TestRejectsMCPErrorEvenWhenHTTPIsOK(t *testing.T) {
 for _,body:=range []string{
  `{"jsonrpc":"2.0","id":"agentbot-gateway-status","result":{"content":[{"type":"text","text":"bad"}],"isError":true}}`,
  `{"jsonrpc":"2.0","id":"wrong","result":{"content":[{"type":"text","text":"ready"}]}}`,
  `{"jsonrpc":"2.0","id":"agentbot-gateway-status","error":{"code":-32000}}`,
 } {
  c:=newClient(roundTripFunc(func(*http.Request)(*http.Response,error){return reply(200,body),nil}))
  if _,err:=c.GatewayStatus(context.Background(),"test-token");!errors.Is(err,ErrInvalidResponse){t.Fatal("MCP failure was mistaken for success")}
 }
}
