import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hiddify/core/preferences/preferences_provider.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/connection/model/connection_status.dart';
import 'package:hiddify/features/connection/notifier/connection_notifier.dart';
import 'package:hiddify/features/home/widget/ipv6/ipv6_failover_banner.dart';
import 'package:hiddify/features/home/widget/ipv6/ipv6_failover_helper.dart';
import 'package:hiddify/features/home/widget/ipv6/ipv6_failover_notifier.dart';
import 'package:hiddify/features/profile/model/profile_entity.dart';
import 'package:hiddify/features/profile/notifier/active_profile_notifier.dart';
import 'package:hiddify/features/proxy/active/active_proxy_notifier.dart';
import 'package:hiddify/features/proxy/model/proxy_entity.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _StubActiveProfile extends ActiveProfile {
  @override
  Stream<ProfileEntity?> build() => Stream.value(null);
}

class _StubConnectionNotifier extends ConnectionNotifier {
  @override
  Stream<ConnectionStatus> build() => Stream.value(const Disconnected());
}

class _StubActiveProxyNotifier extends ActiveProxyNotifier {
  @override
  Stream<ProxyItemEntity> build() => const Stream.empty();
}

class _FakeIpv6FailoverNotifier extends Ipv6FailoverNotifier {
  _FakeIpv6FailoverNotifier(super.ref, Ipv6FailoverState initial)
      : super(probe: const _NoopProbe()) {
    state = initial;
  }

  @override
  Future<void> refreshProbe({bool resetReady = false}) async {}

  @override
  Future<void> toggleMode() async {
    final current = _testStrategy;
    if (current == DomainStrategy.ipv6Only) {
      _testStrategy = DomainStrategy.auto;
    } else {
      _testStrategy = DomainStrategy.ipv6Only;
    }
    toggleCount++;
  }

  DomainStrategy _testStrategy = DomainStrategy.auto;
  int toggleCount = 0;
}

class _NoopProbe implements Ipv6ConnectivityProbe {
  const _NoopProbe();

  @override
  Future<bool> checkLocalIpv6() async => false;

  @override
  Future<bool> checkProxyHealth({
    required int mixedPort,
    required String testUrl,
  }) async =>
      true;

  @override
  Future<RemoteIpv6ProbeResult> checkRemoteIpv6(ActiveNodeTarget target) async =>
      const RemoteIpv6ProbeResult(reachable: false);
}

void main() {
  group('buildRemoteIpv6TestHosts', () {
    test('appends 6 to first subdomain label for SSR nodes', () {
      expect(
        buildRemoteIpv6TestHosts('uscn2.ssrr.today', 'shadowsocksr'),
        equals(['uscn26.ssrr.today']),
      );
      expect(
        buildRemoteIpv6TestHosts('js.ssrr.today', 'ssr'),
        equals(['js6.ssrr.today']),
      );
    });

    test('keeps non-SSR domains unchanged', () {
      expect(
        buildRemoteIpv6TestHosts('txany.ssrr.today', 'anytls'),
        equals(['txany.ssrr.today']),
      );
      expect(
        buildRemoteIpv6TestHosts('uscn2.ssrr.today', 'vless'),
        equals(['uscn2.ssrr.today']),
      );
    });

    test('does not mutate IP literals for SSR nodes', () {
      expect(
        buildRemoteIpv6TestHosts('1.2.3.4', 'shadowsocksr'),
        equals(['1.2.3.4']),
      );
      expect(
        buildRemoteIpv6TestHosts('[2400:3200::1]', 'shadowsocksr'),
        equals(['2400:3200::1']),
      );
    });
  });

  group('isGlobalUnicastIpv6', () {
    test('accepts global unicast IPv6 and rejects local/v4/ULA addresses', () {
      expect(
        isGlobalUnicastIpv6(
          InternetAddress('2603:c021:8013:e33a:0:62fe:5e23:797e'),
        ),
        isTrue,
      );
      expect(isGlobalUnicastIpv6(InternetAddress('2400:3200::1')), isTrue);
      expect(isGlobalUnicastIpv6(InternetAddress('::1')), isFalse);
      expect(isGlobalUnicastIpv6(InternetAddress('fe80::1')), isFalse);
      expect(isGlobalUnicastIpv6(InternetAddress('fdfe:dcba:9876::1')), isFalse);
      expect(isGlobalUnicastIpv6(InternetAddress('150.230.217.82')), isFalse);
    });
  });

  group('extractSingleNodeFromConfig', () {
    test('extracts SSR node from single-node config', () {
      final config = jsonEncode({
        'outbounds': [
          {
            'type': 'selector',
            'tag': 'select',
            'outbounds': ['auto', 'USCN2:7573-1.29'],
            'default': 'USCN2:7573-1.29',
          },
          {
            'type': 'urltest',
            'tag': 'auto',
            'outbounds': ['USCN2:7573-1.29'],
          },
          {
            'type': 'shadowsocksr',
            'tag': 'USCN2:7573-1.29',
            'server': 'uscn2.ssrr.today',
            'server_port': 7573,
          },
          {'type': 'direct', 'tag': 'direct'},
        ],
      });

      final node = extractSingleNodeFromConfig(config);
      expect(node, isNotNull);
      expect(node!.type, 'shadowsocksr');
      expect(node.server, 'uscn2.ssrr.today');
      expect(node.port, 7573);
      expect(node.isSsr, isTrue);
    });

    test('extracts VLESS single-node config (link or single-node subscription)', () {
      final config = jsonEncode({
        'outbounds': [
          {
            'type': 'selector',
            'tag': 'select',
            'outbounds': ['auto', 'JO:2612261819-1.26'],
            'default': 'JO:2612261819-1.26',
          },
          {
            'type': 'urltest',
            'tag': 'auto',
            'outbounds': ['JO:2612261819-1.26'],
          },
          {
            'type': 'vless',
            'tag': 'JO:2612261819-1.26',
            'server': 'jo.ssrr.today',
            'server_port': 42996,
          },
          {'type': 'direct', 'tag': 'direct'},
        ],
      });

      final node = extractSingleNodeFromConfig(config);
      expect(node, isNotNull);
      expect(node!.type, 'vless');
      expect(node.server, 'jo.ssrr.today');
      expect(node.port, 42996);
      expect(node.isSsr, isFalse);
    });

    test('extracts tsubasa and hysteria2 single-node configs', () {
      final tsubasaConfig = jsonEncode({
        'outbounds': [
          {
            'type': 'tsubasa',
            'tag': 'NATUS:16383-1.24 § 0',
            'server': 'natus.ssrr.today',
            'server_port': 16383,
          },
        ],
      });
      final tsubasa = extractSingleNodeFromConfig(tsubasaConfig);
      expect(tsubasa, isNotNull);
      expect(tsubasa!.type, 'tsubasa');
      expect(tsubasa.server, 'natus.ssrr.today');
      expect(
        buildRemoteIpv6TestHosts(tsubasa.server, tsubasa.type),
        equals(['natus.ssrr.today']),
      );

      final hy2Config = jsonEncode({
        'outbounds': [
          {
            'type': 'hysteria2',
            'tag': 'my-NATUS:38226-11.14 § 0',
            'server': 'natus.ssrr.today',
            'server_port': 18226,
          },
        ],
      });
      final hy2 = extractSingleNodeFromConfig(hy2Config);
      expect(hy2, isNotNull);
      expect(hy2!.type, 'hysteria2');
      expect(hy2.server, 'natus.ssrr.today');
      expect(
        buildRemoteIpv6TestHosts(hy2.server, hy2.type),
        equals(['natus.ssrr.today']),
      );
    });

    test('returns null for multi-node configs', () {
      final config = jsonEncode({
        'outbounds': [
          {
            'type': 'vless',
            'tag': 'Node A',
            'server': 'a.example.com',
            'server_port': 443,
          },
          {
            'type': 'shadowsocksr',
            'tag': 'Node B',
            'server': 'uscn2.ssrr.today',
            'server_port': 7573,
          },
        ],
      });

      expect(extractSingleNodeFromConfig(config), isNull);
    });
  });

  group('ConfigOptions defaults', () {
    test('ipv6Mode defaults to enable', () async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();
      final container = ProviderContainer(
        overrides: [
          sharedPreferencesProvider.overrideWith((ref) => prefs),
        ],
      );
      addTearDown(container.dispose);
      await container.read(sharedPreferencesProvider.future);

      expect(container.read(ConfigOptions.ipv6Mode), equals(IPv6Mode.enable));
      expect(
        container.read(ConfigOptions.remoteDnsDomainStrategy),
        equals(DomainStrategy.auto),
      );
    });
  });

  group('Ipv6FailoverBanner widget', () {
    testWidgets('is hidden unless both local and remote IPv6 pass', (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            sharedPreferencesProvider.overrideWith((ref) => prefs),
            activeProfileProvider.overrideWith(_StubActiveProfile.new),
            connectionNotifierProvider.overrideWith(_StubConnectionNotifier.new),
            activeProxyNotifierProvider.overrideWith(_StubActiveProxyNotifier.new),
            ipv6FailoverNotifierProvider.overrideWith(
              (ref) => _FakeIpv6FailoverNotifier(
                ref,
                const Ipv6FailoverState(localIpv6Ok: true),
              ),
            ),
          ],
          child: const MaterialApp(home: Scaffold(body: Ipv6FailoverBanner())),
        ),
      );

      expect(find.text('[IPV6焚决已备]'), findsNothing);
    });

    testWidgets('shows node-styled title card by default and expands on tap',
        (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            sharedPreferencesProvider.overrideWith((ref) => prefs),
            activeProfileProvider.overrideWith(_StubActiveProfile.new),
            connectionNotifierProvider.overrideWith(_StubConnectionNotifier.new),
            activeProxyNotifierProvider.overrideWith(_StubActiveProxyNotifier.new),
            ipv6FailoverNotifierProvider.overrideWith(
              (ref) => _FakeIpv6FailoverNotifier(
                ref,
                const Ipv6FailoverState(localIpv6Ok: true, remoteIpv6Ok: true),
              ),
            ),
          ],
          child: const MaterialApp(home: Scaffold(body: Ipv6FailoverBanner())),
        ),
      );

      // Collapsed by default: only title card is shown with titleMedium style.
      final titleFinder = find.text('[IPV6焚决已备]');
      expect(titleFinder, findsOneWidget);
      expect(find.byType(Card), findsOneWidget);
      expect(find.text('本地ipv6：通'), findsNothing);

      // Expand by tapping title (or hovering).
      await tester.tap(titleFinder);
      await tester.pumpAndSettle();

      expect(find.text('本地ipv6：通'), findsOneWidget);
      expect(find.text('远程ipv6：通'), findsOneWidget);
      expect(find.text('当前模式：ipv4（点击切换）'), findsOneWidget);
      expect(find.text('提示：当断网时会自动切换ipv6'), findsOneWidget);
    });

    testWidgets('displays ipv6 mode in green', (tester) async {
      SharedPreferences.setMockInitialValues({
        'remote-dns-domain-strategy': 'ipv6_only',
      });
      final prefs = await SharedPreferences.getInstance();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            sharedPreferencesProvider.overrideWith((ref) => prefs),
            activeProfileProvider.overrideWith(_StubActiveProfile.new),
            connectionNotifierProvider.overrideWith(_StubConnectionNotifier.new),
            activeProxyNotifierProvider.overrideWith(_StubActiveProxyNotifier.new),
            ipv6FailoverNotifierProvider.overrideWith(
              (ref) => _FakeIpv6FailoverNotifier(
                ref,
                const Ipv6FailoverState(localIpv6Ok: true, remoteIpv6Ok: true),
              ),
            ),
          ],
          child: MaterialApp(
            theme: ThemeData.dark(),
            home: const Scaffold(body: Ipv6FailoverBanner()),
          ),
        ),
      );

      await tester.tap(find.text('[IPV6焚决已备]'));
      await tester.pumpAndSettle();

      final ipv6ModeText = tester.widget<Text>(find.text('当前模式：ipv6（点击切换）'));
      expect(
        ipv6ModeText.style?.color,
        equals(Ipv6FailoverBanner.statusGreenDark),
      );
    });

    testWidgets('displays ipv4 mode in orange when ipv4 is unreachable',
        (tester) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await SharedPreferences.getInstance();
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            sharedPreferencesProvider.overrideWith((ref) => prefs),
            activeProfileProvider.overrideWith(_StubActiveProfile.new),
            connectionNotifierProvider.overrideWith(_StubConnectionNotifier.new),
            activeProxyNotifierProvider.overrideWith(_StubActiveProxyNotifier.new),
            ipv6FailoverNotifierProvider.overrideWith(
              (ref) => _FakeIpv6FailoverNotifier(
                ref,
                const Ipv6FailoverState(
                  localIpv6Ok: true,
                  remoteIpv6Ok: true,
                  ipv4Unreachable: true,
                ),
              ),
            ),
          ],
          child: MaterialApp(
            theme: ThemeData.dark(),
            home: const Scaffold(body: Ipv6FailoverBanner()),
          ),
        ),
      );

      await tester.tap(find.text('[IPV6焚决已备]'));
      await tester.pumpAndSettle();

      final ipv4WarnText = tester.widget<Text>(find.text('当前模式：ipv4（点击切换）'));
      expect(
        ipv4WarnText.style?.color,
        equals(Ipv6FailoverBanner.warningOrange),
      );
    });
  });
}
