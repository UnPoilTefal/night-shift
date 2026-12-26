// Faux serveurs du test de l'exemple d'enquête. Chaque requête reçue est
// journalisée : « <rôle> <méthode> <chemin> ».
const fs = require('fs');
const http = require('http');
const https = require('https');

const role = process.argv[2];
const password = 'e2e-mot-de-passe-de-lecture';

function log(req) {
  console.log(role, req.method, req.url.split('?')[0]);
}

function sources(port) {
  http.createServer((req, res) => {
    log(req);
    const expected = 'Basic ' + Buffer.from('lecture:' + password).toString('base64');
    if (req.headers.authorization !== expected) {
      res.writeHead(401).end();
      return;
    }
    if (req.url.startsWith('/api/v1/query')) {
      res.end('{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[0,"1"]}]}}');
    } else {
      res.end('{"_msg":"une ligne de log"}\n');
    }
  }).listen(port);
}

function tls(port, handler) {
  https.createServer(
    { key: fs.readFileSync('/fakes/key.pem'), cert: fs.readFileSync('/fakes/cert.pem') },
    handler,
  ).listen(port);
}

// L'API d'un cluster, pour « kubectl auth whoami » seulement.
function cluster(req, res) {
  log(req);
  const json = (code, body) => res.writeHead(code, { 'Content-Type': 'application/json' }).end(JSON.stringify(body));
  if (req.headers.authorization !== 'Bearer e2e-jeton-de-cluster') {
    json(401, { kind: 'Status', apiVersion: 'v1', status: 'Failure', reason: 'Unauthorized', message: 'Unauthorized', code: 401 });
  } else if (req.url.includes('selfsubjectreviews')) {
    json(201, { kind: 'SelfSubjectReview', apiVersion: 'authentication.k8s.io/v1', status: { userInfo: { username: 'reader' } } });
  } else if (req.url === '/apis') {
    json(200, { kind: 'APIGroupList', groups: [{ name: 'authentication.k8s.io', versions: [{ groupVersion: 'authentication.k8s.io/v1', version: 'v1' }], preferredVersion: { groupVersion: 'authentication.k8s.io/v1', version: 'v1' } }] });
  } else if (req.url === '/apis/authentication.k8s.io/v1') {
    json(200, { kind: 'APIResourceList', groupVersion: 'authentication.k8s.io/v1', resources: [{ name: 'selfsubjectreviews', kind: 'SelfSubjectReview', namespaced: false, verbs: ['create'] }] });
  } else if (req.url === '/api') {
    json(200, { kind: 'APIVersions', versions: ['v1'] });
  } else {
    json(404, { kind: 'Status', apiVersion: 'v1', status: 'Failure', code: 404 });
  }
}

const plain = (req, res) => { log(req); res.end(role + '\n'); };

if (role === 'sources') {
  sources(9090);
  sources(9428);
} else if (role === 'cluster') {
  tls(6443, cluster);
} else {
  tls(443, plain);
  if (role === 'forge') tls(6443, plain);
}
