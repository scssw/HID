import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:hiddify/core/preferences/preferences_provider.dart';
import 'package:hiddify/features/config_option/data/ai_proxy_manager.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  group('ServiceMode.aiMode', () {
    test('appears next to systemProxy on desktop choices', () {
      final choices = ServiceMode.choices;
      expect(choices.indexOf(ServiceMode.aiMode), equals(choices.indexOf(ServiceMode.systemProxy) + 1));
      expect(ServiceMode.aiMode.key, equals('ai-mode'));
    });

    test('enables system proxy without TUN in singboxConfigOptions', () async {
      SharedPreferences.setMockInitialValues({
        'service-mode': 'ai-mode',
      });
      final prefs = await SharedPreferences.getInstance();
      final container = ProviderContainer(
        overrides: [
          sharedPreferencesProvider.overrideWith((ref) => prefs),
        ],
      );
      addTearDown(container.dispose);
      await container.read(sharedPreferencesProvider.future);

      expect(container.read(ConfigOptions.serviceMode), equals(ServiceMode.aiMode));
      final singboxOpts = await container.read(ConfigOptions.singboxConfigOptions.future);
      expect(singboxOpts.setSystemProxy, isTrue);
      expect(singboxOpts.enableTun, isFalse);
      expect(singboxOpts.enableTunService, isFalse);
    });
  });

  group('buildAiProxyEnvVars', () {
    test('sets HTTP/HTTPS/ALL_PROXY and NO_PROXY for given mixed port', () {
      final vars = buildAiProxyEnvVars(1080);
      expect(vars['HTTP_PROXY'], equals('http://127.0.0.1:1080'));
      expect(vars['http_proxy'], equals('http://127.0.0.1:1080'));
      expect(vars['HTTPS_PROXY'], equals('http://127.0.0.1:1080'));
      expect(vars['https_proxy'], equals('http://127.0.0.1:1080'));
      expect(vars['ALL_PROXY'], equals('http://127.0.0.1:1080'));
      expect(vars['all_proxy'], equals('http://127.0.0.1:1080'));
      expect(vars['NO_PROXY'], equals('localhost,127.0.0.1,::1'));
      expect(vars['no_proxy'], equals('localhost,127.0.0.1,::1'));
    });
  });

  group('mergeAntigravityProxySettings', () {
    test('injects proxy keys while preserving existing user settings', () {
      const existing = '{"editor.fontSize": 14, "workbench.colorTheme": "Dark"}';
      final enabledJson = mergeAntigravityProxySettings(
        existing,
        enable: true,
        proxyUrl: 'http://127.0.0.1:1080',
      );
      final enabledMap = jsonDecode(enabledJson) as Map<String, dynamic>;

      expect(enabledMap['editor.fontSize'], equals(14));
      expect(enabledMap['workbench.colorTheme'], equals('Dark'));
      expect(enabledMap['http.proxy'], equals('http://127.0.0.1:1080'));
      expect(enabledMap['http.proxySupport'], equals('override'));
      expect(enabledMap['http.proxyStrictSSL'], isFalse);

      final disabledJson = mergeAntigravityProxySettings(
        enabledJson,
        enable: false,
      );
      final disabledMap = jsonDecode(disabledJson) as Map<String, dynamic>;
      expect(disabledMap['editor.fontSize'], equals(14));
      expect(disabledMap['workbench.colorTheme'], equals('Dark'));
      expect(disabledMap.containsKey('http.proxy'), isFalse);
      expect(disabledMap.containsKey('http.proxySupport'), isFalse);
      expect(disabledMap.containsKey('http.proxyStrictSSL'), isFalse);
    });
  });

  group('updateShellProfileProxyBlock', () {
    test('appends and cleanly removes managed proxy block in ~/.zshrc', () {
      const original = 'export PATH="/opt/homebrew/bin:\$PATH"\n';
      final enabled = updateShellProfileProxyBlock(
        original,
        enable: true,
        envVars: buildAiProxyEnvVars(1080),
      );
      expect(enabled, contains('export PATH="/opt/homebrew/bin:\$PATH"'));
      expect(enabled, contains('# >>> HID AI PROXY >>>'));
      expect(enabled, contains('export HTTPS_PROXY="http://127.0.0.1:1080"'));
      expect(enabled, contains('export NO_PROXY="localhost,127.0.0.1,::1"'));
      expect(enabled, contains('# <<< HID AI PROXY <<<'));

      final disabled = updateShellProfileProxyBlock(enabled, enable: false);
      expect(disabled, equals(original));
      expect(disabled, isNot(contains('HID AI PROXY')));
    });
  });
}
