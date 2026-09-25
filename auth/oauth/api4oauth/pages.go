// Copyright 2026 Sneat.app

package api4oauth

const devicePageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Authorize device</title><style>body{font:16px system-ui;max-width:42rem;margin:3rem auto;padding:0 1rem}button{padding:.7rem 1rem;margin:.5rem}.card{border:1px solid #ccc;border-radius:12px;padding:1rem}code{font-size:1.2rem}</style></head>
<body><h1>Authorize device</h1><div class="card"><p>Sign-in code: <code id="code"></code></p><p id="client"></p><p id="device"></p><p>Permissions:</p><ul id="scopes"></ul></div>
<p id="status">Loading…</p><button id="approve" disabled>Sign in and approve</button><button id="deny" disabled>Deny</button>
<script type="module">
import{initializeApp}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-app.js';
import{getAuth,GoogleAuthProvider,signInWithPopup}from'https://www.gstatic.com/firebasejs/12.3.0/firebase-auth.js';
const hashParams=new URLSearchParams(location.hash.slice(1)),searchParams=new URLSearchParams(location.search);
const userCode=hashParams.get('code')||searchParams.get('code')||searchParams.get('user_code')||'';
const codeEl=document.getElementById('code'),clientEl=document.getElementById('client'),deviceEl=document.getElementById('device'),scopesEl=document.getElementById('scopes'),statusEl=document.getElementById('status'),approveEl=document.getElementById('approve'),denyEl=document.getElementById('deny');
if(!userCode){statusEl.textContent='Open the link printed by the CLI.';throw Error('Open the link printed by the CLI.')}
const preview=await fetch('/device?format=json&user_code='+encodeURIComponent(userCode),{credentials:'same-origin'}).then(r=>{if(!r.ok)throw Error('This sign-in code is invalid or expired');return r.json()}).catch(e=>{statusEl.textContent=e.message;throw e});
codeEl.textContent=preview.user_code;clientEl.textContent=preview.client.name+' ('+preview.client.product+')';deviceEl.textContent=[preview.device?.name,preview.device?.os,preview.device?.arch,preview.device?.clientVersion].filter(Boolean).join(' · ');preview.scopes.forEach(v=>{const li=document.createElement('li');li.textContent=v;scopesEl.append(li)});statusEl.textContent='Review the request before continuing.';approveEl.disabled=denyEl.disabled=false;
const config=await fetch('/oauth/firebase-config',{credentials:'same-origin'}).then(r=>{if(!r.ok)throw Error('Sign-in configuration is unavailable');return r.json()}).catch(e=>{statusEl.textContent=e.message;throw e}),auth=getAuth(initializeApp(config));
async function decide(decision){approveEl.disabled=denyEl.disabled=true;statusEl.textContent='Signing in…';const result=await signInWithPopup(auth,new GoogleAuthProvider());const idToken=await result.user.getIdToken();const response=await fetch('/oauth/device/decision',{method:'POST',headers:{'Content-Type':'application/json','Authorization':'Bearer '+idToken},body:JSON.stringify({user_code:userCode,decision})});if(!response.ok)throw Error('Authorization could not be completed');statusEl.textContent=decision==='approve'?'Device authorized. You can return to the CLI.':'Authorization denied.'}
approveEl.onclick=()=>decide('approve').catch(e=>{statusEl.textContent=e.message;approveEl.disabled=denyEl.disabled=false});denyEl.onclick=()=>decide('deny').catch(e=>{statusEl.textContent=e.message;approveEl.disabled=denyEl.disabled=false});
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
