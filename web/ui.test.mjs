import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const html = readFileSync(new URL("./index.html", import.meta.url), "utf8");
const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)];
assert.equal(scripts.length, 1, "management UI must contain exactly one inline application script");
const js = scripts[0][1];

test("standalone node workflow exposes save, preview, validate, apply and rollback actions", () => {
  for (const id of ["nodeForm", "saveNode", "previewNode", "validateNode", "applyNode", "rollbackNode", "nodeNotice"]) {
    assert.match(html, new RegExp('id="' + id + '"'), "missing node workflow control: " + id);
  }
  assert.match(js, /api\("\/api\/local\/config","PUT",payload\)/);
  assert.match(js, /api\("\/api\/local\/config\/preview"\)/);
  assert.match(js, /api\("\/api\/local\/config\/validate"\)/);
  assert.match(js, /api\("\/api\/local\/config\/apply","POST",\{confirm:true\}\)/);
  assert.match(js, /api\("\/api\/local\/config\/rollback","POST",\{confirm:true\}\)/);
  assert.match(js, /确认应用当前节点配置/);
  assert.match(js, /确认回滚到上一份备份配置/);
});

test("user management actions call the matching CRUD and credential endpoints", () => {
  for (const id of ["addUser", "userRows", "userEditor", "userEditorForm", "cancelUserEditor", "userNotice"]) {
    assert.match(html, new RegExp('id="' + id + '"'), "missing user workflow control: " + id);
  }
  assert.match(js, /api\("\/api\/local\/users","POST",\{name,enabled:true\}\)/);
  assert.ok(js.includes('api("/api/local/users/"+id,"PUT",changes)'));
  assert.ok(js.includes('api("/api/local/users/"+id,"DELETE")'));
  assert.ok(js.includes('api("/api/local/users/"+id+"/rotate-credential","POST",{})'));
  assert.ok(html.includes("凭据不会在列表中显示"));
  assert.match(js, /showCredential\("新用户凭据",d\.credential\)/);
  assert.match(js, /showCredential\("轮换后的新凭据",d\.credential\)/);
});

test("usage view renders traffic, online IP and policy/Core operational states", () => {
  assert.match(js, /api\("\/api\/local\/usage"\)/);
  for (const field of ["upload_bytes", "download_bytes", "online_ips", "core_running", "online_error", "policy_apply_pending", "policy_sync_updated_at", "policy_sync_error", "updated_at"]) {
    assert.ok(js.includes(field), "usage UI does not consume " + field);
  }
  assert.match(js, /Core 已停止/);
  assert.match(js, /在线 IP 暂不可用/);
  assert.match(js, /策略同步失败/);
  assert.match(js, /用户策略或配置变更等待应用/);
});

test("user values are escaped before insertion into table and credential display", () => {
  assert.match(js, /escapeHTML\(u\.name\)/);
  assert.match(js, /escapeHTML\(ips\)/);
  assert.match(js, /box\.querySelector\("pre"\)\.textContent=credential/);
  assert.doesNotMatch(js, /innerHTML\s*=\s*[^;]*u\.uuid/);
});
