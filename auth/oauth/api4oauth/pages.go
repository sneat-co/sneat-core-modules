// Copyright 2026 Sneat.app

package api4oauth

const devicePageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark">
<title>Approve terminal sign-in</title>
<style>
:root{--bg:#f3f5f8;--surface:#fff;--ink:#172033;--muted:#5e6b7e;--line:#d5dbe4;--action:#2450d6;--action-ink:#fff;--ok:#1f7a4d;--bad:#b42318;--tile:#fff}
@media (prefers-color-scheme:dark){:root{--bg:#0f1522;--surface:#172033;--ink:#e7ecf4;--muted:#9aa6b8;--line:#2e3a4e;--action:#7c9bff;--action-ink:#0f1522;--ok:#5fcf97;--bad:#ff8a80;--tile:#0f1522}}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--ink);font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;padding:24px 16px}
main{width:100%;max-width:30rem;background:var(--surface);border:1px solid var(--line);border-radius:20px;padding:32px 28px}
.brand{margin:0 0 20px;font-size:15px;font-weight:700;color:var(--muted)}
h1{margin:0 0 8px;font-size:26px;line-height:1.2;letter-spacing:-.02em}
.lede{margin:0 0 28px;color:var(--muted)}
.code{display:flex;justify-content:center;align-items:center;gap:6px;margin:0 0 8px;font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace}
.code span{display:grid;place-items:center;flex:1 1 0;min-width:0;max-width:44px;aspect-ratio:44/56;border:1.5px solid var(--line);border-bottom-width:3px;border-radius:10px;background:var(--tile);font-size:26px;font-weight:600}
.code .gap{flex:0 0 12px;aspect-ratio:auto;border:0;background:none;color:var(--muted)}
.approved .code span:not(.gap){border-color:var(--ok);color:var(--ok)}
.denied .code span:not(.gap){color:var(--muted);text-decoration:line-through}
.code-label{margin:0 0 28px;text-align:center;font-size:14px;color:var(--muted)}
dl{display:grid;grid-template-columns:auto 1fr;gap:6px 16px;margin:0 0 28px;font-size:15px}
dt{color:var(--muted)}
dd{margin:0}
dd ul{margin:0;padding-left:18px}
.actions{display:flex;flex-wrap:wrap;gap:10px}
button{font:inherit;font-weight:600;padding:12px 18px;border-radius:12px;border:1.5px solid transparent;cursor:pointer}
#approve{flex:1 1 12rem;background:var(--action);color:var(--action-ink)}
#deny{flex:1 0 auto;background:none;color:var(--ink);border-color:var(--line)}
button:disabled{opacity:.5;cursor:default}
button:focus-visible{outline:3px solid var(--action);outline-offset:2px}
.approved .actions,.denied .actions{display:none}
#status{min-height:1.5em;margin:16px 0 0;font-size:15px;color:var(--muted)}
#status.bad{color:var(--bad)}
@media (max-width:400px){main{padding:24px 18px}.code{gap:4px}.code span{font-size:21px}.code .gap{flex-basis:8px}}
</style></head>
<body><main id="card">
<p class="brand">Sneat</p>
<h1 id="title">Sign in on your terminal</h1>
<p class="lede" id="lede">Check that this code matches the one in your terminal, then approve.</p>
<div class="code" id="code" role="img" aria-label="Sign-in code"></div>
<p class="code-label">Sign-in code</p>
<dl><dt>App</dt><dd id="client">Loading…</dd><dt>Device</dt><dd id="device">Loading…</dd><dt>Access</dt><dd><ul id="scopes"></ul></dd></dl>
<div class="actions"><button id="approve" disabled>Approve with Google</button><button id="deny" disabled>Deny</button></div>
<p id="status" role="status" aria-live="polite">Loading the sign-in request…</p>
</main>
<script type="module">
import{initializeApp}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-app.js';
import{getAuth,GoogleAuthProvider,signInWithPopup}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-auth.js';
const hashParams=new URLSearchParams(location.hash.slice(1)),searchParams=new URLSearchParams(location.search);
const userCode=hashParams.get('code')||searchParams.get('code')||searchParams.get('user_code')||'';
const $=id=>document.getElementById(id),cardEl=$('card'),titleEl=$('title'),ledeEl=$('lede'),codeEl=$('code'),clientEl=$('client'),deviceEl=$('device'),scopesEl=$('scopes'),statusEl=$('status'),approveEl=$('approve'),denyEl=$('deny');
function say(text,tone){statusEl.textContent=text;statusEl.className=tone||''}
function fail(e){say(e.message,'bad');throw e}
function renderCode(c){codeEl.replaceChildren();for(const ch of c){const s=document.createElement('span');if(ch==='-'){s.className='gap';s.textContent='–'}else{s.textContent=ch}codeEl.append(s)}codeEl.setAttribute('aria-label','Sign-in code '+c)}
if(!userCode){titleEl.textContent='Sign-in link is incomplete';ledeEl.textContent='Run sneat auth login in your terminal and open the link it prints.';say('Open the link printed by the CLI.','bad');throw Error('Open the link printed by the CLI.')}
renderCode(userCode);
const preview=await fetch('/device?format=json&user_code='+encodeURIComponent(userCode),{credentials:'same-origin'}).then(r=>{if(!r.ok)throw Error('This sign-in code is invalid or expired. Run sneat auth login again for a new one.');return r.json()}).catch(fail);
renderCode(preview.user_code);titleEl.textContent='Sign in to '+preview.client.name;clientEl.textContent=preview.client.name;
const d=preview.device||{};deviceEl.textContent=[d.name,[d.os,d.arch].filter(Boolean).join(' '),d.clientVersion&&'version '+d.clientVersion].filter(Boolean).join(', ')||'Unknown device';
scopesEl.replaceChildren();preview.scopes.forEach(v=>{const li=document.createElement('li');li.textContent=v;scopesEl.append(li)});
const config=await fetch('/oauth/firebase-config',{credentials:'same-origin'}).then(r=>{if(!r.ok)throw Error('Google sign-in is unavailable right now. Try again in a few minutes.');return r.json()}).catch(fail),auth=getAuth(initializeApp(config));
say('Approve only if you started this sign-in yourself.');approveEl.disabled=denyEl.disabled=false;
function popupMessage(e){return e&&e.code==='auth/popup-closed-by-user'?'Google sign-in was closed. Try again when ready.':e&&e.code==='auth/popup-blocked'?'Your browser blocked the Google sign-in window. Allow pop-ups for this site and try again.':e.message}
async function decide(decision){approveEl.disabled=denyEl.disabled=true;say('Waiting for Google sign-in…');const result=await signInWithPopup(auth,new GoogleAuthProvider());const idToken=await result.user.getIdToken();say(decision==='approve'?'Approving…':'Denying…');const response=await fetch('/oauth/device/decision',{method:'POST',headers:{'Content-Type':'application/json','Authorization':'Bearer '+idToken},body:JSON.stringify({user_code:userCode,decision})});if(!response.ok){const body=await response.json().catch(()=>({}));throw Error('The sign-in could not be completed'+(body.error_description?' ('+body.error_description+')':'')+'. Run sneat auth login again.')}
if(decision==='approve'){cardEl.classList.add('approved');titleEl.textContent='You’re signed in';ledeEl.textContent='Go back to your terminal. You can close this tab.'}else{cardEl.classList.add('denied');titleEl.textContent='Sign-in denied';ledeEl.textContent='Nothing was shared with the terminal. You can close this tab.'}say('')}
approveEl.onclick=()=>decide('approve').catch(e=>{say(popupMessage(e),'bad');approveEl.disabled=denyEl.disabled=false});denyEl.onclick=()=>decide('deny').catch(e=>{say(popupMessage(e),'bad');approveEl.disabled=denyEl.disabled=false});
</script></body></html>`

const authorizePageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Sign in</title><style>body{font:16px system-ui;max-width:42rem;margin:3rem auto;padding:0 1rem}button{padding:.7rem 1rem}.card{border:1px solid #ccc;border-radius:12px;padding:1rem}</style></head>
<body><h1>Sign in</h1><div class="card"><p id="client"></p><p>Permissions:</p><ul id="scopes"></ul></div><p id="status">Loading…</p><button id="continue" disabled>Continue with Google</button>
<script type="module">
import{initializeApp}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-app.js';import{getAuth,GoogleAuthProvider,signInWithPopup}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-auth.js';
const q=new URLSearchParams(location.search);q.set('format','json');const preview=await fetch('/oauth/authorize?'+q).then(r=>{if(!r.ok)throw Error('Sign-in request is invalid');return r.json()});
const config=await fetch('/oauth/firebase-config',{credentials:'same-origin'}).then(r=>{if(!r.ok)throw Error('Sign-in configuration is unavailable');return r.json()}),auth=getAuth(initializeApp(config));
const clientEl=document.getElementById('client'),scopesEl=document.getElementById('scopes'),statusEl=document.getElementById('status'),button=document.getElementById('continue');clientEl.textContent='Continue to '+preview.client.name;preview.scopes.forEach(v=>{const li=document.createElement('li');li.textContent=v;scopesEl.append(li)});statusEl.textContent='Review the request before continuing.';button.disabled=false;
button.onclick=async()=>{button.disabled=true;try{const result=await signInWithPopup(auth,new GoogleAuthProvider()),idToken=await result.user.getIdToken(),body=new URLSearchParams(location.search);const response=await fetch('/oauth/authorize',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded','Authorization':'Bearer '+idToken},body});if(!response.ok)throw Error('Sign-in could not be completed');const issued=await response.json(),redirect=new URL(issued.redirect_uri);redirect.searchParams.set('code',issued.code);redirect.searchParams.set('state',issued.state);location.assign(redirect)}catch(e){statusEl.textContent=e.message;button.disabled=false}};
</script></body></html>`
