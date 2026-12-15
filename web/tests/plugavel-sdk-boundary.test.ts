import { expect, test } from "bun:test";
import { isPlugavelEndpoint, plugavelAuthorizationURL } from "../src/sdk/plugavel";

function fixture(origin = "https://agentbot.example.invalid") {
 const url = new URL("https://ops.ciatto.app/oauth/authorize");
 for (const [key, value] of Object.entries({
  response_type: "code", code_challenge_method: "S256", code_challenge: "synthetic-challenge",
  client_id: "synthetic-client", state: "synthetic-state", redirect_uri: origin + "/api/plugins/oauth/callback",
 })) url.searchParams.set(key, value);
 return url;
}

test("explicit Plugável authorization matches the current installation", () => {
 for (const origin of ["https://agentbot.example.invalid", "http://127.0.0.1:3100", "http://[::1]:3100"]) {
  expect(plugavelAuthorizationURL(fixture(origin).href, origin)).toContain("/oauth/authorize");
 }
 expect(() => plugavelAuthorizationURL(fixture().href, "https://other.example.invalid")).toThrow();
 expect(() => plugavelAuthorizationURL(fixture().href, "http://127.0.0.1:3100")).toThrow();
});

test("ambiguous critical OAuth parameters are rejected", () => {
 for (const key of ["response_type", "code_challenge_method", "code_challenge", "client_id", "state", "redirect_uri"]) {
  const url = fixture();
  url.searchParams.append(key, url.searchParams.get(key)!);
  expect(() => plugavelAuthorizationURL(url.href)).toThrow();
 }
});

test("callback ambiguity and noncanonical gateway remain rejected", () => {
 for (const suffix of ["?", "#", "?fixture=1", "#fixture"]) {
  const url = fixture();
  url.searchParams.set("redirect_uri", url.searchParams.get("redirect_uri")! + suffix);
  expect(() => plugavelAuthorizationURL(url.href)).toThrow();
 }
 const url = fixture();
 url.hostname = "ops.ciatto.app.example.invalid";
 expect(() => plugavelAuthorizationURL(url.href)).toThrow();
 expect(isPlugavelEndpoint("https://ops.ciatto.app/mcp")).toBe(true);
 expect(isPlugavelEndpoint("https://other.example.invalid/mcp")).toBe(false);
});
