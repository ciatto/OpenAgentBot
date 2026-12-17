package plugavel

import (
 "context"
 "crypto"
 "crypto/rand"
 "crypto/rsa"
 "crypto/sha256"
 "encoding/base64"
 "encoding/json"
 "net/http"
 "testing"
 "time"
)

func TestVerifyConsentIdentityBindsCoreClientNonceAndOwner(t *testing.T) {
 key,err:=rsa.GenerateKey(rand.Reader,2048)
 if err!=nil { t.Fatal(err) }
 enc:=base64.RawURLEncoding
 jwk:=signingKey{ID:"test-key",Algorithm:"RS256",Type:"RSA",Use:"sig",Modulus:enc.EncodeToString(key.N.Bytes()),Exponent:"AQAB"}
 jwks,err:=json.Marshal(map[string]any{"keys":[]signingKey{jwk}})
 if err!=nil { t.Fatal(err) }
 c:=newClient(roundTripFunc(func(r *http.Request)(*http.Response,error){
  if r.URL.String()!=coreJWKS || r.Method!=http.MethodGet || r.Header.Get("Authorization")!="" { t.Fatal("invalid key retrieval") }
  return reply(200,string(jwks)),nil
 }))
 const nonce="a-unique-32-byte-test-nonce-value"
 const owner="user-A"
 const client="dedicated-client"
 now:=time.Now().Unix()
 header:=enc.EncodeToString([]byte(`{"alg":"RS256","kid":"test-key"}`))
 makeToken:=func(aud any, subject, withNonce string, expiration int64)string{
  claims,_:=json.Marshal(map[string]any{"iss":coreIssuer,"aud":aud,"azp":client,"sub":subject,"nonce":withNonce,"iat":now,"exp":expiration})
  signed:=header+"."+enc.EncodeToString(claims)
  hash:=sha256.Sum256([]byte(signed))
  sig,e:=rsa.SignPKCS1v15(rand.Reader,key,crypto.SHA256,hash[:])
  if e!=nil { t.Fatal(e) }
  return signed+"."+enc.EncodeToString(sig)
 }
 if err:=c.VerifyConsentIdentity(context.Background(),makeToken([]string{client},owner,nonce,now+180),client,nonce,owner);err!=nil{t.Fatal(err)}
 for _,token:=range []string{
  makeToken("login-client",owner,nonce,now+180),
  makeToken(client,"user-B",nonce,now+180),
  makeToken(client,owner,"nonce-from-another-attempt",now+180),
  makeToken(client,owner,nonce,now-60),
  makeToken([]string{client,"another-client"},owner,nonce,now+180),
 } {
  if err:=c.VerifyConsentIdentity(context.Background(),token,client,nonce,owner);err!=ErrInvalidConsent {t.Fatal("accepted invalid consent identity")}
 }
}
