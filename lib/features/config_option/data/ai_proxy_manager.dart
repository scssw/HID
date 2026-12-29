import 'dart:convert';
import 'dart:ffi';
import 'dart:io';

import 'package:ffi/ffi.dart';
import 'package:hiddify/utils/custom_loggers.dart';
import 'package:path/path.dart' as p;
import 'package:win32/win32.dart';

/// Pure helper returning the environment variables injected in AI Mode so
/// Codex, Antigravity, Claude, PowerShell, curl, git, npm, pip, etc. route
/// HTTP/HTTPS traffic cleanly through sing-box's local mixed proxy port.
Map<String, String> buildAiProxyEnvVars(int port, {String host = '127.0.0.1'}) {
  final httpUrl = 'http://$host:$port';
  const noProxy = 'localhost,127.0.0.1,::1';
  return {
    'HTTP_PROXY': httpUrl,
    'http_proxy': httpUrl,
    'HTTPS_PROXY': httpUrl,
    'https_proxy': httpUrl,
    'ALL_PROXY': httpUrl,
    'all_proxy': httpUrl,
    'NO_PROXY': noProxy,
    'no_proxy': noProxy,
  };
}

const _aiProxyEnvKeys = <String>[
  'HTTP_PROXY',
  'http_proxy',
  'HTTPS_PROXY',
  'https_proxy',
  'ALL_PROXY',
  'all_proxy',
  'NO_PROXY',
  'no_proxy',
];

/// Merges or removes Antigravity (`settings.json`) proxy keys while preserving
/// all other user settings.
String mergeAntigravityProxySettings(
  String? existingJson, {
  required bool enable,
  String? proxyUrl,
}) {
  final data = <String, dynamic>{};
  if (existingJson != null && existingJson.trim().isNotEmpty) {
    try {
      final decoded = jsonDecode(existingJson);
      if (decoded is Map<String, dynamic>) {
        data.addAll(decoded);
      }
    } catch (_) {
      // Preserve empty map fallback if file was malformed
    }
  }

  if (enable && proxyUrl != null && proxyUrl.isNotEmpty) {
    data['http.proxy'] = proxyUrl;
    data['http.proxySupport'] = 'override';
    data['http.proxyStrictSSL'] = false;
  } else {
    data.remove('http.proxy');
    data.remove('http.proxySupport');
    data.remove('http.proxyStrictSSL');
  }

  return const JsonEncoder.withIndent('    ').convert(data);
}

const _shellBlockStart = '# >>> HID AI PROXY >>>';
const _shellBlockEnd = '# <<< HID AI PROXY <<<';

/// Inserts, updates, or removes the managed shell proxy export block in a
/// Unix shell rc file (e.g. macOS `~/.zshrc`) while preserving all user lines.
String updateShellProfileProxyBlock(
  String? existingContent, {
  required bool enable,
  Map<String, String>? envVars,
}) {
  final raw = existingContent ?? '';
  final blockRegex = RegExp(
    '\\n?${RegExp.escape(_shellBlockStart)}[\\s\\S]*?${RegExp.escape(_shellBlockEnd)}\\n?',
  );
  var cleaned = raw.replaceAll(blockRegex, '\n');
  if (cleaned.trim().isEmpty) {
    cleaned = '';
  } else {
    cleaned = '${cleaned.trimRight()}\n';
  }

  if (!enable || envVars == null || envVars.isEmpty) {
    return cleaned;
  }

  final buffer = StringBuffer();
  if (cleaned.isNotEmpty) {
    buffer.write(cleaned);
    buffer.writeln();
  }
  buffer.writeln(_shellBlockStart);
  for (final entry in envVars.entries) {
    buffer.writeln('export ${entry.key}="${entry.value}"');
  }
  buffer.writeln(_shellBlockEnd);
  return buffer.toString();
}

abstract interface class AiProxyManager {
  Future<void> enable({required int port, String host = '127.0.0.1'});
  Future<void> disable();
}

class DefaultAiProxyManager with InfraLogger implements AiProxyManager {
  const DefaultAiProxyManager();

  @override
  Future<void> enable({required int port, String host = '127.0.0.1'}) async {
    final httpUrl = 'http://$host:$port';
    loggy.info('enabling AI proxy mode -> $httpUrl');

    if (Platform.isWindows) {
      _setWindowsUserEnvVars(buildAiProxyEnvVars(port, host: host));
    } else if (Platform.isMacOS) {
      final envVars = buildAiProxyEnvVars(port, host: host);
      await _setMacOsLaunchctlEnvVars(envVars);
      await _configureUnixShellProfiles(enable: true, envVars: envVars);
    } else if (Platform.isLinux) {
      await _configureUnixShellProfiles(
        enable: true,
        envVars: buildAiProxyEnvVars(port, host: host),
      );
    }

    await _configureAntigravitySettings(enable: true, proxyUrl: httpUrl);
    await _configureGitGlobalProxy(enable: true, proxyUrl: httpUrl);
  }

  @override
  Future<void> disable() async {
    loggy.info('disabling AI proxy mode');

    if (Platform.isWindows) {
      _clearWindowsUserEnvVars();
    } else if (Platform.isMacOS) {
      await _clearMacOsLaunchctlEnvVars();
      await _configureUnixShellProfiles(enable: false);
    } else if (Platform.isLinux) {
      await _configureUnixShellProfiles(enable: false);
    }

    await _configureAntigravitySettings(enable: false);
    await _configureGitGlobalProxy(enable: false);
  }

  void _setWindowsUserEnvVars(Map<String, String> vars) {
    final phKey = calloc<HKEY>();
    final subKey = 'Environment'.toNativeUtf16();
    try {
      final openStatus = RegOpenKeyEx(
        HKEY_CURRENT_USER,
        subKey,
        0,
        REG_SAM_FLAGS.KEY_SET_VALUE | REG_SAM_FLAGS.KEY_QUERY_VALUE,
        phKey,
      );
      if (openStatus != WIN32_ERROR.ERROR_SUCCESS) {
        loggy.warning('RegOpenKeyEx(HKCU\\Environment) failed: $openStatus');
        return;
      }

      final hKey = phKey.value;
      try {
        for (final entry in vars.entries) {
          final namePtr = entry.key.toNativeUtf16();
          final valPtr = entry.value.toNativeUtf16();
          try {
            // Byte length including UTF-16 null terminator
            final byteLen = (entry.value.length + 1) * 2;
            RegSetValueEx(
              hKey,
              namePtr,
              0,
              REG_VALUE_TYPE.REG_SZ,
              valPtr.cast<Uint8>(),
              byteLen,
            );
          } finally {
            calloc.free(namePtr);
            calloc.free(valPtr);
          }
        }
      } finally {
        RegCloseKey(hKey);
      }

      _broadcastWindowsEnvChange();
    } catch (e, st) {
      loggy.warning('failed setting Windows user proxy env vars', e, st);
    } finally {
      calloc.free(subKey);
      calloc.free(phKey);
    }
  }

  void _clearWindowsUserEnvVars() {
    final phKey = calloc<HKEY>();
    final subKey = 'Environment'.toNativeUtf16();
    try {
      final openStatus = RegOpenKeyEx(
        HKEY_CURRENT_USER,
        subKey,
        0,
        REG_SAM_FLAGS.KEY_SET_VALUE,
        phKey,
      );
      if (openStatus != WIN32_ERROR.ERROR_SUCCESS) {
        return;
      }

      final hKey = phKey.value;
      try {
        for (final key in _aiProxyEnvKeys) {
          final namePtr = key.toNativeUtf16();
          try {
            RegDeleteValue(hKey, namePtr);
          } finally {
            calloc.free(namePtr);
          }
        }
      } finally {
        RegCloseKey(hKey);
      }

      _broadcastWindowsEnvChange();
    } catch (e, st) {
      loggy.warning('failed clearing Windows user proxy env vars', e, st);
    } finally {
      calloc.free(subKey);
      calloc.free(phKey);
    }
  }

  void _broadcastWindowsEnvChange() {
    final lParam = 'Environment'.toNativeUtf16();
    final result = calloc<IntPtr>();
    try {
      SendMessageTimeout(
        HWND_BROADCAST,
        WM_SETTINGCHANGE,
        0,
        lParam.address,
        SEND_MESSAGE_TIMEOUT_FLAGS.SMTO_ABORTIFHUNG,
        2000,
        result,
      );
    } finally {
      calloc.free(lParam);
      calloc.free(result);
    }
  }

  Future<void> _setMacOsLaunchctlEnvVars(Map<String, String> vars) async {
    for (final entry in vars.entries) {
      try {
        await Process.run('launchctl', ['setenv', entry.key, entry.value]);
      } catch (_) {}
    }
  }

  Future<void> _clearMacOsLaunchctlEnvVars() async {
    for (final key in _aiProxyEnvKeys) {
      try {
        await Process.run('launchctl', ['unsetenv', key]);
      } catch (_) {}
    }
  }

  Future<void> _configureUnixShellProfiles({
    required bool enable,
    Map<String, String>? envVars,
  }) async {
    final home = Platform.environment['HOME'];
    if (home == null || home.isEmpty) return;

    final targets = <String>[
      p.join(home, '.zshrc'),
      if (File(p.join(home, '.bash_profile')).existsSync())
        p.join(home, '.bash_profile'),
      if (File(p.join(home, '.bashrc')).existsSync()) p.join(home, '.bashrc'),
    ];

    for (final path in targets) {
      try {
        final file = File(path);
        if (!enable && !await file.exists()) continue;
        final existing = await file.exists() ? await file.readAsString() : null;
        final updated = updateShellProfileProxyBlock(
          existing,
          enable: enable,
          envVars: envVars,
        );
        if (updated != (existing ?? '')) {
          await file.writeAsString(updated);
        }
      } catch (e, st) {
        loggy.warning('failed updating shell profile [$path]', e, st);
      }
    }
  }

  String? _antigravitySettingsPath() {
    if (Platform.isWindows) {
      final appData = Platform.environment['APPDATA'];
      if (appData == null || appData.isEmpty) return null;
      return p.join(appData, 'Antigravity', 'User', 'settings.json');
    }
    if (Platform.isMacOS) {
      final home = Platform.environment['HOME'];
      if (home == null || home.isEmpty) return null;
      return p.join(
        home,
        'Library',
        'Application Support',
        'Antigravity',
        'User',
        'settings.json',
      );
    }
    if (Platform.isLinux) {
      final home = Platform.environment['HOME'];
      if (home == null || home.isEmpty) return null;
      return p.join(home, '.config', 'Antigravity', 'User', 'settings.json');
    }
    return null;
  }

  Future<void> _configureAntigravitySettings({
    required bool enable,
    String? proxyUrl,
  }) async {
    final settingsPath = _antigravitySettingsPath();
    if (settingsPath == null) return;
    try {
      final file = File(settingsPath);
      if (!enable && !await file.exists()) {
        return;
      }
      if (!await file.parent.exists()) {
        await file.parent.create(recursive: true);
      }
      final existing = await file.exists() ? await file.readAsString() : null;
      final updated = mergeAntigravityProxySettings(
        existing,
        enable: enable,
        proxyUrl: proxyUrl,
      );
      await file.writeAsString(updated);
    } catch (e, st) {
      loggy.warning('failed updating Antigravity settings.json', e, st);
    }
  }

  Future<void> _configureGitGlobalProxy({
    required bool enable,
    String? proxyUrl,
  }) async {
    try {
      if (enable && proxyUrl != null && proxyUrl.isNotEmpty) {
        await Process.run(
          'git',
          ['config', '--global', 'http.proxy', proxyUrl],
        );
        await Process.run(
          'git',
          ['config', '--global', 'https.proxy', proxyUrl],
        );
      } else {
        await Process.run(
          'git',
          ['config', '--global', '--unset-all', 'http.proxy'],
        );
        await Process.run(
          'git',
          ['config', '--global', '--unset-all', 'https.proxy'],
        );
      }
    } catch (e) {
      // Git may not be installed on every machine; fail silently.
      loggy.debug('git global proxy update skipped: $e');
    }
  }
}
