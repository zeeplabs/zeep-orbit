#!/bin/sh
# Runs inside a container with the chart's securityContext.
set -u
export HOME=/tmp npm_config_cache=/tmp/npmcache npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false CI=true
mkdir -p /work/s && cp -r /tpl/. /work/s/ && cd /work/s
echo "== install (network allowed, no llexec)"
npm install --ignore-scripts --no-audit --no-fund >/tmp/install.log 2>&1; echo "install exit=$?"
echo "== typecheck under landlock"
/llexec npx --no-install tsc -b >/tmp/tc.log 2>&1; echo "typecheck exit=$?"; tail -3 /tmp/tc.log
echo "== lint under landlock"
/llexec npm run lint --if-present >/tmp/lint.log 2>&1; echo "lint exit=$?"; tail -3 /tmp/lint.log
echo "== build under landlock"
/llexec npx vite build --base ./ >/tmp/build.log 2>&1; echo "build exit=$?"; tail -4 /tmp/build.log
echo "== control: a step that tries TCP under landlock"
/llexec node -e "require('net').connect(443,'1.1.1.1').on('error',e=>console.log('node connect:',e.code)).on('connect',()=>console.log('node connect: OK (not blocked)'))" 2>&1 | tail -2
echo "== control: node loopback listen+connect under landlock"
/llexec node -e "const n=require('net');const s=n.createServer().listen(0,'127.0.0.1',()=>{n.connect(s.address().port,'127.0.0.1').on('error',e=>console.log('loopback:',e.code))});setTimeout(()=>process.exit(0),1000)" 2>&1 | tail -3
