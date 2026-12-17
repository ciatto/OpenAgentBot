import { expect, test } from "bun:test";
import { isVisionLocalOrigin, visionAuthorizationURL, VISION_SCOPES } from "../src/sdk/plugavel/vision";
const origin="http://127.0.0.1:3100";
function fixture(){
 const u=new URL("https://id.ciatto.app/oauth/authorize");
 u.search=new URLSearchParams({response_type:"code",client_id:"mcp_fixture",redirect_uri:origin+"/api/browser-vision/oauth/callback",resource:"https://api.plugavel.com",scope:VISION_SCOPES,state:"a".repeat(43),code_challenge_method:"S256",code_challenge:"b".repeat(43)}).toString();
 return u;
}
test("local Browser Use validates exact OAuth destination and callback",()=>{
 expect(isVisionLocalOrigin(origin)).toBe(true);
 expect(isVisionLocalOrigin("https://agentbot.chat")).toBe(false);
 expect(isVisionLocalOrigin("http://localhost:3100")).toBe(false);
 expect(visionAuthorizationURL(fixture().href,origin)).toBe(fixture().href);
});
test("local Browser Use rejects ambiguous parameters and nonlocal redirects",()=>{
 for(const [key,value] of [["resource","https://mcp.plugavel.com"],["scope",VISION_SCOPES+" offline_access"],["redirect_uri","http://127.0.0.1:9999/api/browser-vision/oauth/callback"],["code_challenge_method","plain"]]){
 const u=fixture();u.searchParams.set(key,value);expect(()=>visionAuthorizationURL(u.href,origin)).toThrow();
 }
 const u=fixture();u.searchParams.append("state","x");expect(()=>visionAuthorizationURL(u.href,origin)).toThrow();
 expect(()=>visionAuthorizationURL(fixture().href,"https://agentbot.chat")).toThrow();
 expect(()=>visionAuthorizationURL(fixture().href.replace("id.ciatto.app","evil.invalid"),origin)).toThrow();
});
