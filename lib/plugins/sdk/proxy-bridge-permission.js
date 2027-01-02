'use strict';

const { isIP } = require('node:net');
const { requireCondition } = require('./errors');

function canonicalBridgeHost(host) {
  if (typeof host !== 'string' || !host || host.length > 253 || host !== host.toLowerCase()) return false;
  const family = isIP(host);
  if (family === 4) {
    const octets = host.split('.').map(Number);
    return host !== '0.0.0.0' && !(octets[0] >= 224 && octets[0] <= 239);
  }
  if (family === 6) {
    if (host.includes('%') || host.includes('.') || host === '::' || host.startsWith('ff') || /^::ffff:[0-9a-f]{1,4}:[0-9a-f]{1,4}$/.test(host)) return false;
    try { return new URL(`http://[${host}]/`).hostname === `[${host}]`; } catch (_error) { return false; }
  }
  return !/^[0-9.]+$/.test(host) && host.split('.').every(label =>
    label.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(label));
}

function objectWithKeys(value, keys) {
  return value && typeof value === 'object' && !Array.isArray(value)
    && Object.keys(value).length === keys.length && keys.every(key => Object.hasOwn(value, key));
}

function boundedArray(value, min, max) {
  return Array.isArray(value) && value.length >= min && value.length <= max;
}

function validPorts(ports, min, maxCount) {
  return boundedArray(ports, 1, maxCount) && new Set(ports).size === ports.length
    && ports.every(port => Number.isInteger(port) && port >= min && port <= 65535);
}

// Artifact authority ceiling only; configuration/confirmation cannot turn this
// into a host admission. Array order and object property order match Go.
function normalizeProxyBridgePermission(value) {
  const valid = objectWithKeys(value, ['listen', 'upstream', 'targets'])
    && objectWithKeys(value.listen, ['hosts', 'ports'])
    && boundedArray(value.listen.hosts, 1, 2)
    && new Set(value.listen.hosts).size === value.listen.hosts.length
    && value.listen.hosts.every(host => host === '127.0.0.1' || host === '::1')
    && validPorts(value.listen.ports, 0, 16)
    && objectWithKeys(value.upstream, ['endpoints', 'managedRefs'])
    && boundedArray(value.upstream.endpoints, 0, 16)
    && boundedArray(value.upstream.managedRefs, 0, 1)
    && value.upstream.endpoints.length + value.upstream.managedRefs.length > 0
    && value.upstream.managedRefs.every(ref => ref === 'proxy.serve.current')
    && value.upstream.endpoints.every(endpoint => objectWithKeys(endpoint, ['scheme', 'host', 'port'])
      && (endpoint.scheme === 'socks5h' || endpoint.scheme === 'socks5')
      && canonicalBridgeHost(endpoint.host) && validPorts([endpoint.port], 1, 1))
    && new Set(value.upstream.endpoints.map(endpoint => JSON.stringify([endpoint.scheme, endpoint.host, endpoint.port]))).size === value.upstream.endpoints.length
    && objectWithKeys(value.targets, ['allTCP', 'authorities'])
    && typeof value.targets.allTCP === 'boolean'
    && boundedArray(value.targets.authorities, value.targets.allTCP ? 0 : 1, value.targets.allTCP ? 0 : 64)
    && value.targets.authorities.every(authority => objectWithKeys(authority, ['host', 'ports'])
      && canonicalBridgeHost(authority.host) && validPorts(authority.ports, 1, 32))
    && new Set(value.targets.authorities.map(authority => authority.host)).size === value.targets.authorities.length;
  requireCondition(valid, 'plugin_permission_proxy_bridge_invalid',
    'proxyBridge 必须声明明确的回环监听、SOCKS 上游和 TCP 目标范围');
  return {
    listen: { hosts: [...value.listen.hosts], ports: [...value.listen.ports] },
    upstream: {
      endpoints: value.upstream.endpoints.map(endpoint => ({ scheme: endpoint.scheme, host: endpoint.host, port: endpoint.port })),
      managedRefs: [...value.upstream.managedRefs]
    },
    targets: {
      allTCP: value.targets.allTCP,
      authorities: value.targets.authorities.map(authority => ({ host: authority.host, ports: [...authority.ports] }))
    }
  };
}

module.exports = { normalizeProxyBridgePermission };
