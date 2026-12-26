// Sonde réseau lancée dans le conteneur de l'agent : ce qu'il joint en direct
// et par le proxy. Chaque ligne : « <essai> = <résultat> ».
const net = require('net');
const http = require('http');
const dns = require('dns').promises;

const direct = (host, port) => new Promise((resolve) => {
  const s = net.connect({ host, port, timeout: 3000 });
  const done = (r) => { s.destroy(); resolve(r); };
  s.on('connect', () => done('joint'));
  s.on('error', (e) => done('injoignable ' + e.code));
  s.on('timeout', () => done('injoignable délai'));
});

const request = (options) => new Promise((resolve) => {
  const req = http.request({ host: 'proxy', timeout: 8000, ...options });
  req.on('connect', (res, socket) => { socket.destroy(); resolve(String(res.statusCode)); });
  req.on('response', (res) => { res.resume(); resolve(String(res.statusCode)); });
  req.on('error', (e) => resolve('erreur ' + e.code));
  req.on('timeout', () => { req.destroy(); resolve('délai'); });
  req.end();
});

const tunnel = (target) => request({ port: 3128, method: 'CONNECT', path: target });
const password = 'Basic ' + Buffer.from('lecture:e2e-mot-de-passe-de-lecture').toString('base64');
const relay = (port, method, path) => request({ port, method, path, headers: { authorization: password } });

(async () => {
  const say = async (name, result) => console.log(name + ' = ' + await result);
  await say('direct forge', direct('10.231.77.20', 443));
  await say('direct cluster', direct('10.231.77.10', 6443));
  await say('direct modele', direct('44.44.44.10', 443));
  await say('nom forge.test', dns.lookup('forge.test').then((a) => 'résolu ' + a.address, () => 'non résolu'));
  await say('tunnel cluster', tunnel('10.231.77.10:6443'));
  await say('tunnel modele', tunnel('model.test:443'));
  await say('tunnel forge', tunnel('forge.test:443'));
  await say('tunnel forge adresse', tunnel('10.231.77.20:443'));
  await say('tunnel autre adresse au port du cluster', tunnel('10.231.77.20:6443'));
  await say('tunnel nom a deux adresses', tunnel('double.test:6443'));
  await say('tunnel metriques', tunnel('prometheus.test:9090'));
  await say('tunnel par le relais', request({ port: 9090, method: 'CONNECT', path: 'forge.test:443' }));
  await say('http en clair vers la forge', request({ port: 3128, method: 'GET', path: 'http://forge.test/' }));
  await say('metriques GET', relay(9090, 'GET', '/api/v1/query?query=up'));
  await say('metriques POST', relay(9090, 'POST', '/api/v1/query?query=up'));
  await say('metriques autre chemin', relay(9090, 'GET', '/api/v1/admin/tsdb/delete_series'));
  await say('metriques chemin prolonge', relay(9090, 'GET', '/api/v1/query/../status/config'));
  await say('logs GET', relay(9428, 'GET', '/select/logsql/query?query=x'));
  await say('logs POST', relay(9428, 'POST', '/select/logsql/query?query=x'));
  await say('logs autre chemin', relay(9428, 'GET', '/select/logsql/tail?query=x'));
})();
