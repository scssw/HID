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
    Duration disconnectGracePeriod = const Duration(seconds: 3),
  })  : _manager = manager,
        _disconnectGracePeriod = disconnectGracePeriod,
        super(false) {
    if (PlatformUtils.isDesktop) {
      _init();
    }
  }

  final Ref _ref;
  final AiProxyManager _manager;
  final Duration _disconnectGracePeriod;
  int? _appliedPort;
  Timer? _disableDebounceTimer;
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

  void _cancelDisableTimer() {
    _disableDebounceTimer?.cancel();
    _disableDebounceTimer = null;
  }

  void _enqueueSync({
    required bool notifyOnChange,
    bool forceDisableDisconnected = false,
  }) {
    _serial = _serial.then(
      (_) => _sync(
        notifyOnChange: notifyOnChange,
        forceDisableDisconnected: forceDisableDisconnected,
      ),
    );
  }

  Future<void> _sync({
    required bool notifyOnChange,
    bool forceDisableDisconnected = false,
  }) async {
    if (_disposed) return;

    final mode = _ref.read(ConfigOptions.serviceMode);
    final port = _ref.read(ConfigOptions.mixedPort);
    final connStatus = _ref.read(connectionNotifierProvider).valueOrNull;
    final isConnected = connStatus is Connected;
    final isTransitioning =
        connStatus is Connecting || connStatus is Disconnecting;

    if (mode == ServiceMode.aiMode && isConnected) {
      _cancelDisableTimer();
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
      return;
    }

    // While still in AI Mode and already active, keep AI proxy intact across
    // transient reconnects (adding/switching nodes, config reloads) so we
    // don't thrash Registry / WM_SETTINGCHANGE / Git / settings.json.
    if (mode == ServiceMode.aiMode && state) {
      if (isTransitioning) {
        _cancelDisableTimer();
        return;
      }
      if (!forceDisableDisconnected) {
        // Genuine disconnect: debounce briefly in case a restart immediately
        // transitions DISCONNECTED -> CONNECTING -> CONNECTED.
        _disableDebounceTimer ??= Timer(_disconnectGracePeriod, () {
          _disableDebounceTimer = null;
          _enqueueSync(notifyOnChange: false, forceDisableDisconnected: true);
        });
        return;
      }
    }

    // Either switched away from AI Mode, or debounce elapsed while disconnected.
    _cancelDisableTimer();
    if (state) {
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
    _cancelDisableTimer();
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
    _cancelDisableTimer();
    super.dispose();
  }
}
