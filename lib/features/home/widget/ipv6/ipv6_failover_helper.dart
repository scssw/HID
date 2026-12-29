import 'dart:async';
import 'dart:convert';
import 'dart:io';

class ActiveNodeTarget {
  const ActiveNodeTarget({
    required this.tag,
    required this.type,
    required this.server,
    required this.port,
  });

  final String tag;
  final String type;
  final String server;
  final int port;

  bool get isSsr {
    final lower = type.toLowerCase();
    return lower == 'shadowsocksr' || lower == 'ssr';
  }

  bool get isUdpOnly {
    const udpTypes = {
      'hysteria',
      'hysteria2',
      'hy',
      'hy2',
      'tuic',
      'wireguard',
      'tsubasa',
    };
    return udpTypes.contains(type.toLowerCase());
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is ActiveNodeTarget &&
          tag == other.tag &&
          type == other.type &&
          server == other.server &&
          port == other.port;

  @override
  int get hashCode => Object.hash(tag, type, server, port);

  @override
  String toString() =>
      'ActiveNodeTarget(tag: $tag, type: $type, server: $server, port: $port)';
}

class RemoteIpv6ProbeResult {
  const RemoteIpv6ProbeResult({
    required this.reachable,
    this.testedHost,
  });

  final bool reachable;
  final String? testedHost;
}

const _nonProxyOutboundTypes = {
  'selector',
  'urltest',
  'url-test',
  'direct',
  'block',
  'dns',
  'custom',
};

ActiveNodeTarget? _outboundToTarget(Map<String, dynamic> outbound) {
  final rawType = outbound['type'];
  if (rawType is! String || _nonProxyOutboundTypes.contains(rawType.toLowerCase())) {
    return null;
  }

  final tag = outbound['tag'] is String ? outbound['tag'] as String : '';
  if (tag.contains('§hide§')) {
    return null;
  }

  String server = '';
  int port = 0;

  final rawServer = outbound['server'];
  if (rawServer is String && rawServer.trim().isNotEmpty) {
    server = rawServer.trim();
  }
  final rawPort = outbound['server_port'];
  if (rawPort is int) {
    port = rawPort;
  } else if (rawPort is String) {
    port = int.tryParse(rawPort) ?? 0;
  }

  // WireGuard may store endpoint inside `peers` array
  if (server.isEmpty && outbound['peers'] is List) {
    for (final peer in (outbound['peers'] as List).whereType<Map<String, dynamic>>()) {
      final peerServer = peer['server'];
      if (peerServer is String && peerServer.trim().isNotEmpty) {
        server = peerServer.trim();
        final peerPort = peer['server_port'];
        if (peerPort is int) {
          port = peerPort;
        } else if (peerPort is String) {
          port = int.tryParse(peerPort) ?? 0;
        }
        break;
      }
    }
  }

  if (server.isEmpty) return null;

  return ActiveNodeTarget(
    tag: tag,
    type: rawType,
    server: server,
    port: port,
  );
}

/// Extracts the proxy outbound ONLY when [configJson] is a single-node profile
/// (either a single-node link or a subscription containing exactly one proxy
/// node). Returns `null` for multi-node profiles so IPv6 failover stays off.
ActiveNodeTarget? extractSingleNodeFromConfig(String configJson) {
  try {
    final decoded = jsonDecode(configJson);
    if (decoded is! Map<String, dynamic>) return null;
    final outbounds = decoded['outbounds'];
    if (outbounds is! List) return null;

    final proxyTargets = <ActiveNodeTarget>[];
    for (final item in outbounds.whereType<Map<String, dynamic>>()) {
      final target = _outboundToTarget(item);
      if (target != null) {
        proxyTargets.add(target);
      }
    }

    if (proxyTargets.length != 1) return null;
    return proxyTargets.single;
  } catch (_) {
    return null;
  }
}

/// Builds the host(s) to probe for remote IPv6 reachability.
///
/// For SSR (`shadowsocksr` / `ssr`) nodes with a domain host, appends `6` to
/// the first subdomain label before testing (e.g. `uscn2.ssrr.today` ->
/// `uscn26.ssrr.today`).
List<String> buildRemoteIpv6TestHosts(String server, String type) {
  var cleaned = server.trim();
  if (cleaned.isEmpty) return const [];
  if (cleaned.startsWith('[') && cleaned.endsWith(']') && cleaned.length > 2) {
    cleaned = cleaned.substring(1, cleaned.length - 1).trim();
  }

  final lowerType = type.toLowerCase();
  final isSsr = lowerType == 'shadowsocksr' || lowerType == 'ssr';
  if (!isSsr) {
    return [cleaned];
  }

  // Never modify IPv4 or IPv6 literals.
  if (InternetAddress.tryParse(cleaned) != null) {
    return [cleaned];
  }

  final dotIndex = cleaned.indexOf('.');
  if (dotIndex <= 0) {
    return [cleaned];
  }

  final firstLabel = cleaned.substring(0, dotIndex);
  final rest = cleaned.substring(dotIndex);
  final withSix = '${firstLabel}6$rest';
  if (firstLabel.endsWith('6')) {
    return [withSix, cleaned];
  }
  return [withSix];
}

/// Returns true if [addr] is a global unicast IPv6 address (`2000::/3`).
bool isGlobalUnicastIpv6(InternetAddress addr) {
  if (addr.type != InternetAddressType.IPv6) return false;
  if (addr.isLoopback || addr.isLinkLocal || addr.isMulticast) return false;
  final raw = addr.rawAddress;
  if (raw.length != 16) return false;
  return (raw[0] & 0xe0) == 0x20;
}

abstract interface class Ipv6ConnectivityProbe {
  Future<bool> checkLocalIpv6();
  Future<RemoteIpv6ProbeResult> checkRemoteIpv6(ActiveNodeTarget target);
  Future<bool> checkProxyHealth({
    required int mixedPort,
    required String testUrl,
  });
}

class DefaultIpv6ConnectivityProbe implements Ipv6ConnectivityProbe {
  const DefaultIpv6ConnectivityProbe();

  static const _localIpv6Endpoints = <(String, int)>[
    ('2400:3200::1', 443), // AliDNS IPv6
    ('2400:3200:baba::1', 443), // AliDNS IPv6 backup
    ('2402:4e00::', 53), // DNSPod IPv6
    ('2400:da00::6666', 53), // Baidu DNS IPv6
    ('2606:4700:4700::1111', 443), // Cloudflare IPv6
    ('2001:4860:4860::8888', 443), // Google IPv6
  ];

  @override
  Future<bool> checkLocalIpv6() async {
    final completer = Completer<bool>();
    var remaining = _localIpv6Endpoints.length;

    for (final (ip, port) in _localIpv6Endpoints) {
      unawaited(
        _tryTcpConnect(InternetAddress(ip), port, const Duration(seconds: 3))
            .then((ok) {
          if (ok) {
            if (!completer.isCompleted) completer.complete(true);
          } else {
            remaining--;
            if (remaining <= 0 && !completer.isCompleted) {
              completer.complete(false);
            }
          }
        }),
      );
    }

    return completer.future;
  }

  @override
  Future<RemoteIpv6ProbeResult> checkRemoteIpv6(ActiveNodeTarget target) async {
    final hosts = buildRemoteIpv6TestHosts(target.server, target.type);
    if (hosts.isEmpty) {
      return const RemoteIpv6ProbeResult(reachable: false);
    }

    for (final host in hosts) {
      final addresses = await resolveIpv6Addresses(host);
      if (addresses.isNotEmpty) {
        return RemoteIpv6ProbeResult(reachable: true, testedHost: host);
      }
    }

    return RemoteIpv6ProbeResult(reachable: false, testedHost: hosts.first);
  }

  Future<List<InternetAddress>> resolveIpv6Addresses(String host) async {
    final literal = InternetAddress.tryParse(host);
    if (literal != null) {
      if (isGlobalUnicastIpv6(literal)) {
        return [literal];
      }
      return const [];
    }

    try {
      final lookedUp = await InternetAddress.lookup(
        host,
        type: InternetAddressType.IPv6,
      ).timeout(const Duration(seconds: 4));
      final valid = lookedUp.where(isGlobalUnicastIpv6).toList();
      if (valid.isNotEmpty) return valid;
    } catch (_) {}

    // Fallback to direct DoH JSON AAAA lookup (includes IPv6 DoH endpoint so
    // resolution still works if local IPv4 is down).
    final encodedHost = Uri.encodeQueryComponent(host);
    final dohUrls = <String>[
      'https://[2400:3200::1]/resolve?name=$encodedHost&type=AAAA',
      'https://223.5.5.5/resolve?name=$encodedHost&type=AAAA',
      'https://1.1.1.1/dns-query?name=$encodedHost&type=AAAA',
    ];

    for (final dohUrl in dohUrls) {
      final result = await _queryDohAAAA(dohUrl);
      if (result.isNotEmpty) return result;
    }

    return const [];
  }

  Future<List<InternetAddress>> _queryDohAAAA(String dohUrl) async {
    final client = HttpClient();
    client.connectionTimeout = const Duration(seconds: 3);
    client.findProxy = (_) => 'DIRECT';
    try {
      final request = await client
          .getUrl(Uri.parse(dohUrl))
          .timeout(const Duration(seconds: 3));
      request.headers.set(HttpHeaders.acceptHeader, 'application/dns-json');
      final response = await request.close().timeout(const Duration(seconds: 3));
      if (response.statusCode != 200) return const [];
      final body = await response
          .transform(utf8.decoder)
          .join()
          .timeout(const Duration(seconds: 3));
      final json = jsonDecode(body);
      if (json is! Map<String, dynamic>) return const [];
      final answers = json['Answer'];
      if (answers is! List) return const [];
      final result = <InternetAddress>[];
      for (final item in answers.whereType<Map<String, dynamic>>()) {
        if (item['type'] == 28 && item['data'] is String) {
          final parsed = InternetAddress.tryParse((item['data'] as String).trim());
          if (parsed != null && isGlobalUnicastIpv6(parsed)) {
            result.add(parsed);
          }
        }
      }
      return result;
    } catch (_) {
      return const [];
    } finally {
      client.close(force: true);
    }
  }

  Future<bool> _tryTcpConnect(
    InternetAddress address,
    int port,
    Duration timeout,
  ) async {
    Socket? socket;
    try {
      socket = await Socket.connect(address, port, timeout: timeout);
      return true;
    } catch (_) {
      return false;
    } finally {
      try {
        socket?.destroy();
      } catch (_) {}
    }
  }

  @override
  Future<bool> checkProxyHealth({
    required int mixedPort,
    required String testUrl,
  }) async {
    final urls = <String>{
      if (testUrl.trim().isNotEmpty) testUrl.trim(),
      'http://cp.cloudflare.com',
      'http://www.gstatic.com/generate_204',
    }.toList();

    for (final url in urls) {
      final ok = await _probeUrlViaProxy(url, mixedPort);
      if (ok) return true;
    }
    return false;
  }

  Future<bool> _probeUrlViaProxy(String url, int mixedPort) async {
    final client = HttpClient();
    client.connectionTimeout = const Duration(seconds: 4);
    client.findProxy = (_) => 'PROXY 127.0.0.1:$mixedPort';
    try {
      final uri = Uri.parse(url);
      final request = await client
          .getUrl(uri)
          .timeout(const Duration(seconds: 4));
      request.followRedirects = false;
      request.headers.set(HttpHeaders.connectionHeader, 'close');
      final response = await request.close().timeout(const Duration(seconds: 4));
      await response.drain<void>().timeout(const Duration(seconds: 2));
      return response.statusCode >= 100 && response.statusCode < 600;
    } catch (_) {
      return false;
    } finally {
      client.close(force: true);
    }
  }
}
