import 'dart:async';
import 'dart:io';

import 'package:hiddify/core/notification/in_app_notification_controller.dart';
import 'package:hiddify/features/config_option/data/ai_proxy_manager.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/connection/model/connection_status.dart';
import 'package:hiddify/features/connection/notifier/connection_notifier.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hiddify/utils/custom_loggers.dart';
import 'package:hiddify/utils/platform_utils.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';

final aiProxyManagerProvider = Provider<AiProxyManager>(
  (ref) => const DefaultAiProxyManager(),
);

final aiProxyControllerProvider =
    StateNotifierProvider<AiProxyController, bool>((ref) {
  return AiProxyController(
    ref,
    manager: ref.read(aiProxyManagerProvider),
  );
});

/// Keeps desktop AI proxy environment (WinINET via sing-box, user env vars,
/// Antigravity settings.json, and Git HTTPS proxy) synchronized with
/// [ServiceMode.aiMode] and active VPN/proxy connection state.
class AiProxyController extends StateNotifier<bool> with AppLogger {
  AiProxyController(
    this._ref, {
    required AiProxyManager manager,
  })  : _manager = manager,
        super(false) {
    if (PlatformUtils.isDesktop) {
      _init();
    }
  }

  final Ref _ref;
  final AiProxyManager _manager;
  int? _appliedPort;
  Future<void> _serial = Future.value();
  bool _disposed = false;

  void _init() {
    _ref.listen<ServiceMode>(
      ConfigOptions.serviceMode,
      (previous, next) {
        final switchedByUser = previous != null && previous != next;
        _enqueueSync(notifyOnChange: switchedByUser);
      },
    );

    _ref.listen<int>(
      ConfigOptions.mixedPort,
      (previous, next) {
        if (previous != next && state) {
          _enqueueSync(notifyOnChange: false);
        }
      },
    );

    _ref.listen<AsyncValue<ConnectionStatus>>(
      connectionNotifierProvider,
      (_, __) {
        _enqueueSync(notifyOnChange: false);
      },
      fireImmediately: true,
    );
  }

  void _enqueueSync({required bool notifyOnChange}) {
    _serial = _serial.then((_) => _sync(notifyOnChange: notifyOnChange));
  }

  Future<void> _sync({required bool notifyOnChange}) async {
    if (_disposed) return;

    final mode = _ref.read(ConfigOptions.serviceMode);
    final port = _ref.read(ConfigOptions.mixedPort);
    final connStatus = _ref.read(connectionNotifierProvider).valueOrNull;
    final isConnected = connStatus is Connected;
    final shouldBeActive = mode == ServiceMode.aiMode && isConnected;

    if (shouldBeActive) {
      if (!state || _appliedPort != port) {
        await _manager.enable(port: port);
        if (_disposed) return;
        _appliedPort = port;
        state = true;
        if (notifyOnChange) {
          final terminalLabel = Platform.isMacOS ? '终端 (zsh)' : 'PowerShell';
          _ref.read(inAppNotificationControllerProvider).showSuccessToast(
                'AI模式已开启 (127.0.0.1:$port)：Codex / Antigravity / Claude / $terminalLabel 已走代理',
              );
        }
      }
    } else if (state) {
      await _manager.disable();
      if (_disposed) return;
      _appliedPort = null;
      state = false;
      if (notifyOnChange) {
        _ref
            .read(inAppNotificationControllerProvider)
            .showInfoToast('已退出 AI模式，代理环境变量与配置已清理');
      }
    } else if (notifyOnChange && mode == ServiceMode.aiMode && !isConnected) {
      _ref
          .read(inAppNotificationControllerProvider)
          .showInfoToast('已选择 AI模式，连接节点后将自动生效');
    }
  }

  Future<void> cleanupOnQuit() async {
    if (!PlatformUtils.isDesktop) return;
    if (state || _ref.read(ConfigOptions.serviceMode) == ServiceMode.aiMode) {
      await _manager.disable();
      _appliedPort = null;
      if (!_disposed) {
        state = false;
      }
    }
  }

  @override
  void dispose() {
    _disposed = true;
    super.dispose();
  }
}
