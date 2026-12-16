// Package plugavel implements the fixed AgentBot Cloud connection to Plugável.
// It is intentionally independent of local runners and configurable providers.
package plugavel

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net/http"
 "strings"
 "time"
)

const (
 Resource = "https://api.plugavel.com/v1/integrations/unified"
 Scopes = "openid organizations.read ai:models:read ai:generate mcp:resources:read"
 modelsURL = "https://api.plugavel.com/v1/models"
 completionURL = "https://api.plugavel.com/v1/chat/completions"
 mcpURL = Resource + "/mcp"
 gatewayTool = "plugavel.gateway_status"
 maxBody = 2 << 20
)

var ErrNoCredential = errors.New("plugavel credential missing")
var ErrInvalidResponse = errors.New("invalid Plugavel response")

// StatusError intentionally omits request bodies, upstream payloads and credentials.
type StatusError struct { Status int }
func (e StatusError) Error() string { return fmt.Sprintf("Plugavel returned HTTP %d",e.Status) }

type Client struct { http *http.Client }

func New() *Client { return newClient(nil) }
func newClient(rt http.RoundTripper) *Client {
 if rt == nil { rt = &http.Transport{ForceAttemptHTTP2: true, ResponseHeaderTimeout: 20*time.Second} }
 return &Client{http:&http.Client{Transport:rt,Timeout:45*time.Second,CheckRedirect:func(*http.Request,[]*http.Request) error { return http.ErrUseLastResponse }}}
}

type Model struct { ID string `json:"id"` }
type Message struct { Role string `json:"role"`; Content string `json:"content"` }

func (c *Client) Models(ctx context.Context, token string) ([]Model,error) {
 var result struct { Data []Model `json:"data"` }
 if err := c.request(ctx,token,http.MethodGet,modelsURL,nil,&result); err != nil { return nil,err }
 if result.Data==nil {return nil,ErrInvalidResponse}
 return result.Data,nil
}

func (c *Client) Complete(ctx context.Context, token, model string, messages []Message) (string,error) {
 if strings.TrimSpace(model)=="" || len(messages)==0 { return "",errors.New("Plugavel model and messages required") }
 payload := struct { Model string `json:"model"`; Messages []Message `json:"messages"`; Stream bool `json:"stream"` }{model,messages,false}
 var result struct { Choices []struct { Message Message `json:"message"` } `json:"choices"` }
 if err := c.request(ctx,token,http.MethodPost,completionURL,payload,&result); err != nil { return "",err }
 if len(result.Choices)==0 || strings.TrimSpace(result.Choices[0].Message.Content)=="" {return "",ErrInvalidResponse}
 return result.Choices[0].Message.Content,nil
}

// GatewayStatus invokes only the approved read-only resource. The upstream
// payload is application data, not a permission decision or trusted instruction.
func (c *Client) GatewayStatus(ctx context.Context, token string) (json.RawMessage,error) {
 const id = "agentbot-gateway-status"
 payload := map[string]any{"jsonrpc":"2.0","id":id,"method":"tools/call","params":map[string]any{"name":gatewayTool,"arguments":map[string]string{}}}
 var result struct { Version string `json:"jsonrpc"`; ID string `json:"id"`; Error json.RawMessage `json:"error"`; Result json.RawMessage `json:"result"` }
 if err := c.request(ctx,token,http.MethodPost,mcpURL,payload,&result); err != nil {return nil,err}
 if result.Version!="2.0" || result.ID!=id || len(result.Error)!=0 || len(result.Result)==0 {return nil,ErrInvalidResponse}
 var toolResult struct { Content []json.RawMessage `json:"content"`; IsError bool `json:"isError"` }
 if err:=json.Unmarshal(result.Result,&toolResult); err!=nil || toolResult.IsError || len(toolResult.Content)==0 {return nil,ErrInvalidResponse}
 return result.Result,nil
}

func (c *Client) request(ctx context.Context,token,method,endpoint string,payload,dst any) error {
 if endpoint == coreJWKS {
  if token != "" || method != http.MethodGet || payload != nil {return ErrInvalidResponse}
 } else {
  if endpoint != modelsURL && endpoint != completionURL && endpoint != mcpURL {return ErrInvalidResponse}
  if token=="" || strings.ContainsAny(token," \r\n\t") {return ErrNoCredential}
 }
 var body io.Reader
 if payload!=nil {
  b,err:=json.Marshal(payload)
  if err!=nil || len(b)>maxBody {return errors.New("invalid Plugavel request body")}
  body=bytes.NewReader(b)
 }
 req,err:=http.NewRequestWithContext(ctx,method,endpoint,body)
 if err!=nil {return errors.New("could not construct Plugavel request")}
 if token != "" {req.Header.Set("Authorization","Bearer "+token)}
 req.Header.Set("Accept","application/json")
 if payload!=nil {req.Header.Set("Content-Type","application/json")}
 resp,err:=c.http.Do(req)
 if err!=nil {return errors.New("Plugavel connection failed")}
 defer resp.Body.Close()
 if resp.StatusCode!=http.StatusOK {return StatusError{resp.StatusCode}}
 b,err:=io.ReadAll(io.LimitReader(resp.Body,maxBody+1))
 if err!=nil || len(b)>maxBody || json.Unmarshal(b,dst)!=nil {return ErrInvalidResponse}
 return nil
}
