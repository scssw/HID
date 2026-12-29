import 'dart:async';

import 'package:hiddify/core/notification/in_app_notification_controller.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/connection/model/connection_status.dart';
import 'package:hiddify/features/connection/notifier/connection_notifier.dart';
import 'package:hiddify/features/home/widget/ipv6/ipv6_failover_helper.dart';
import 'package:hiddify/features/profile/data/profile_data_providers.dart';
import 'package:hiddify/features/profile/model/profile_entity.dart';
import 'package:hiddify/features/profile/notifier/active_profile_notifier.dart';
import 'package:hiddify/features/proxy/active/active_proxy_notifier.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hiddify/utils/custom_loggers.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';

class Ipv6FailoverState {
  const Ipv6FailoverState({
    this.localIpv6Ok = false,
    this.remoteIpv6Ok = false,
    this.isChecking = false,
    this.isSwitching = false,
    this.autoSwitched = false,
    this.ipv4Unreachable = false,
    this.manualIpv4Override = false,
    this.testedHost,
    this.activeNodeType,
  });

  final bool localIpv6Ok;
  final bool remoteIpv6Ok;
  final bool isChecking;
  final bool isSwitching;
  final bool autoSwitched;
  final bool ipv4Unreachable;
  final bool manualIpv4Override;
  final String? testedHost;
  final String? activeNodeType;

  bool get isReady => localIpv6Ok && remoteIpv6Ok;

  Ipv6FailoverState copyWith({
    bool? localIpv6Ok,
    bool? remoteIpv6Ok,
    bool? isChecking,
    bool? isSwitching,
    bool? autoSwitched,
    bool? ipv4Unreachable,
    bool? manualIpv4Override,
    String? testedHost,
    String? activeNodeType,
    bool clearTestedHost = false,
  }) {
    return Ipv6FailoverState(
      localIpv6Ok: localIpv6Ok ?? this.localIpv6Ok,
      remoteIpv6Ok: remoteIpv6Ok ?? this.remoteIpv6Ok,
      isChecking: isChecking ?? this.isChecking,
      isSwitching: isSwitching ?? this.isSwitching,
      autoSwitched: autoSwitched ?? this.autoSwitched,
      ipv4Unreachable: ipv4Unreachable ?? this.ipv4Unreachable,
      manualIpv4Override: manualIpv4Override ?? this.manualIpv4Override,
      testedHost: clearTestedHost ? null : (testedHost ?? this.testedHost),
      activeNodeType: activeNodeType ?? this.activeNodeType,
    );
  }
}

final ipv6ConnectivityProbeProvider = Provider<Ipv6ConnectivityProbe>(
  (ref) => const DefaultIpv6ConnectivityProbe(),
);

final ipv6FailoverNotifierProvider =
    StateNotifierProvider<Ipv6FailoverNotifier, Ipv6FailoverState>((ref) {
  return Ipv6FailoverNotifier(
    ref,
    probe: ref.read(ipv6ConnectivityProbeProvider),
  );
});

class Ipv6FailoverNotifier extends StateNotifier<Ipv6FailoverState>
    with AppLogger {
  Ipv6FailoverNotifier(
    this._ref, {
    required Ipv6ConnectivityProbe probe,
  })  : _probe = probe,
        super(const Ipv6FailoverState()) {
    _init();
  }

  final Ref _ref;
  final Ipv6ConnectivityProbe _probe;

  Timer? _healthTimer;
  Timer? _retryHealthTimer;
  Timer? _graceTimer;
  int _probeGeneration = 0;
  int _consecutiveFailures = 0;
  bool _isHealthChecking = false;
  bool _isSwitching = false;
  bool _disposed = false;
  String? _lastProfileKey;
  DomainStrategy _previousIpv4Strategy = DomainStrategy.auto;

  void _init() {
    final currentStrategy = _ref.read(ConfigOptions.remoteDnsDomainStrategy);
    if (currentStrategy != DomainStrategy.ipv6Only) {
      _previousIpv4Strategy = currentStrategy;
    }

    _ref.listen<AsyncValue<ProfileEntity?>>(
      activeProfileProvider,
      (_, next) {
        final profile = next.valueOrNull;
        final key = profile == null
            ? null
            : '${profile.id}:${profile.lastUpdate.millisecondsSinceEpoch}';
        if (key != _lastProfileKey) {
          _lastProfileKey = key;
          unawaited(refreshProbe(resetReady: true));
        }
      },
      fireImmediately: true,
    );

    _ref.listen(
      activeProxyNotifierProvider,
      (_, next) {
        final proxy = next.valueOrNull;
        if (proxy == null) return;

        // If urlTest reported timeout while connected in IPv4 mode, trigger an
        // immediate health verification instead of waiting for the next poll.
        if (proxy.urlTestDelay >= 65000 && _shouldMonitorIpv4()) {
          unawaited(_runHealthCheck());
        }
      },
    );

    _ref.listen<AsyncValue<ConnectionStatus>>(
      connectionNotifierProvider,
      (previous, next) {
        final prevStatus = previous?.valueOrNull;
        final nextStatus = next.valueOrNull;

        if (nextStatus is Connected) {
          _consecutiveFailures = 0;
          if (!state.isReady) {
            unawaited(refreshProbe());
          }
          _scheduleHealthMonitor();
        } else if (nextStatus is Disconnected) {
          _stopHealthMonitor();
          _consecutiveFailures = 0;
          if (prevStatus is Connected || prevStatus is Connecting) {
            unawaited(refreshProbe());
          }
        }
      },
      fireImmediately: true,
    );

    _ref.listen<DomainStrategy>(
      ConfigOptions.remoteDnsDomainStrategy,
      (_, next) {
        if (next == DomainStrategy.ipv6Only) {
          _stopHealthMonitor();
          _consecutiveFailures = 0;
        } else {
          _previousIpv4Strategy = next;
          _consecutiveFailures = 0;
          final connStatus = _ref.read(connectionNotifierProvider).valueOrNull;
          if (connStatus is Connected) {
            _scheduleHealthMonitor();
          }
        }
      },
    );
  }

  bool get isIpv6Mode =>
      _ref.read(ConfigOptions.remoteDnsDomainStrategy) ==
      DomainStrategy.ipv6Only;

  bool _shouldMonitorIpv4() {
    if (_disposed || _isSwitching || !state.isReady) return false;
    final connStatus = _ref.read(connectionNotifierProvider).valueOrNull;
    if (connStatus is! Connected) return false;
    return !isIpv6Mode;
  }

  void _stopHealthMonitor() {
    _graceTimer?.cancel();
    _graceTimer = null;
    _healthTimer?.cancel();
    _healthTimer = null;
    _retryHealthTimer?.cancel();
    _retryHealthTimer = null;
  }

  void _scheduleHealthMonitor() {
    _stopHealthMonitor();
    if (_disposed || isIpv6Mode) return;

    // Give sing-box a short grace period after connecting before probing.
    _graceTimer = Timer(const Duration(seconds: 6), () {
      if (_disposed) return;
      _healthTimer?.cancel();
      _healthTimer = Timer.periodic(const Duration(seconds: 10), (_) {
        unawaited(_runHealthCheck());
      });
      unawaited(_runHealthCheck());
    });
  }

  Future<void> _runHealthCheck() async {
    if (_isHealthChecking || !_shouldMonitorIpv4()) return;
    _isHealthChecking = true;
    try {
      final mixedPort = _ref.read(ConfigOptions.mixedPort);
      final testUrl = _ref.read(ConfigOptions.connectionTestUrl);
      final healthy = await _probe.checkProxyHealth(
        mixedPort: mixedPort,
        testUrl: testUrl,
      );
      if (_disposed || !_shouldMonitorIpv4()) return;

      if (healthy) {
        _consecutiveFailures = 0;
        _retryHealthTimer?.cancel();
        _retryHealthTimer = null;
        if (state.ipv4Unreachable || state.manualIpv4Override) {
          state = state.copyWith(
            ipv4Unreachable: false,
            manualIpv4Override: false,
          );
        }
        return;
      }

      _consecutiveFailures++;
      if (!state.ipv4Unreachable) {
        state = state.copyWith(ipv4Unreachable: true);
      }
      loggy.warning(
        'IPv4 connectivity health check failed ($_consecutiveFailures/2, manualOverride=${state.manualIpv4Override})',
      );

      if (state.manualIpv4Override) {
        // User manually chose IPv4 mode: show orange-yellow status without
        // overriding their manual choice.
        return;
      }

      if (_consecutiveFailures == 1) {
        // Confirm disconnect quickly after 2 seconds to avoid transient blips.
        _retryHealthTimer?.cancel();
        _retryHealthTimer = Timer(const Duration(seconds: 2), () {
          unawaited(_runHealthCheck());
        });
      } else if (_consecutiveFailures >= 2) {
        _consecutiveFailures = 0;
        _stopHealthMonitor();
        await switchToIpv6(isAuto: true);
      }
    } finally {
      _isHealthChecking = false;
    }
  }

  Future<void> refreshProbe({
    bool resetReady = false,
  }) async {
    if (_disposed) return;
    final gen = ++_probeGeneration;

    final profile = _ref.read(activeProfileProvider).valueOrNull;
    if (profile == null) {
      if (!_disposed) {
        state = const Ipv6FailoverState();
      }
      return;
    }

    if (resetReady) {
      state = state.copyWith(
        localIpv6Ok: false,
        remoteIpv6Ok: false,
        isChecking: true,
        autoSwitched: false,
        ipv4Unreachable: false,
        manualIpv4Override: false,
        clearTestedHost: true,
      );
    } else {
      state = state.copyWith(isChecking: true);
    }

    ActiveNodeTarget? target;
    try {
      final resolver = _ref.read(profilePathResolverProvider);
      final file = resolver.file(profile.id);
      if (await file.exists()) {
        final content = await file.readAsString();
        target = extractSingleNodeFromConfig(content);
      }
    } catch (e, st) {
      loggy.warning('failed reading active profile config for IPv6 probe', e, st);
    }

    if (_disposed || gen != _probeGeneration) return;

    if (target == null) {
      state = state.copyWith(
        localIpv6Ok: false,
        remoteIpv6Ok: false,
        isChecking: false,
        clearTestedHost: true,
      );
      return;
    }

    final localOk = await _probe.checkLocalIpv6();
    if (_disposed || gen != _probeGeneration) return;

    if (!localOk) {
      loggy.info(
        'IPv6 probe [${profile.name}]: localIpv6=false, node=${target.type} ${target.server}:${target.port}',
      );
      state = state.copyWith(
        localIpv6Ok: false,
        remoteIpv6Ok: false,
        isChecking: false,
        activeNodeType: target.type,
        clearTestedHost: true,
      );
      return;
    }

    final remoteResult = await _probe.checkRemoteIpv6(target);
    if (_disposed || gen != _probeGeneration) return;

    loggy.info(
      'IPv6 probe [${profile.name}]: localIpv6=$localOk, remoteIpv6=${remoteResult.reachable}, node=${target.type} ${target.server}:${target.port}, testedHost=${remoteResult.testedHost}',
    );

    state = state.copyWith(
      localIpv6Ok: localOk,
      remoteIpv6Ok: remoteResult.reachable,
      isChecking: false,
      testedHost: remoteResult.testedHost,
      activeNodeType: target.type,
    );

    if (state.isReady &&
        _ref.read(connectionNotifierProvider).valueOrNull is Connected &&
        !isIpv6Mode &&
        _healthTimer == null &&
        _graceTimer == null) {
      _scheduleHealthMonitor();
    }
  }

  Future<void> toggleMode() async {
    if (_disposed || _isSwitching) return;
    if (isIpv6Mode) {
      await switchToIpv4(isManual: true);
    } else {
      await switchToIpv6();
    }
  }

  Future<void> switchToIpv6({bool isAuto = false}) async {
    if (_disposed || _isSwitching) return;
    _isSwitching = true;
    _stopHealthMonitor();
    state = state.copyWith(
      isSwitching: true,
      manualIpv4Override: false,
    );

    try {
      final currentStrategy = _ref.read(ConfigOptions.remoteDnsDomainStrategy);
      if (currentStrategy != DomainStrategy.ipv6Only) {
        _previousIpv4Strategy = currentStrategy;
      }

      if (_ref.read(ConfigOptions.ipv6Mode) == IPv6Mode.disable) {
        await _ref.read(ConfigOptions.ipv6Mode.notifier).update(IPv6Mode.enable);
      }
      // Updating ConfigOptions triggers ConfigOptionNotifier -> ConnectionWrapper
      // to perform a single serialized reconnect automatically when connected.
      await _ref
          .read(ConfigOptions.remoteDnsDomainStrategy.notifier)
          .update(DomainStrategy.ipv6Only);

      if (isAuto) {
        _ref
            .read(inAppNotificationControllerProvider)
            .showInfoToast('检测到断网，已自动切换至 IPv6 模式');
      }

      if (!_disposed) {
        state = state.copyWith(
          isSwitching: false,
          autoSwitched: isAuto,
          ipv4Unreachable: false,
          manualIpv4Override: false,
        );
      }
    } catch (e, st) {
      loggy.warning('failed switching to IPv6 mode', e, st);
      if (!_disposed) {
        state = state.copyWith(isSwitching: false);
      }
    } finally {
      _isSwitching = false;
    }
  }

  Future<void> switchToIpv4({bool isManual = false}) async {
    if (_disposed || _isSwitching) return;
    _isSwitching = true;
    state = state.copyWith(
      isSwitching: true,
      manualIpv4Override: isManual,
    );

    try {
      final restoreStrategy = _previousIpv4Strategy == DomainStrategy.ipv6Only
          ? DomainStrategy.auto
          : _previousIpv4Strategy;
      // Updating ConfigOptions triggers ConfigOptionNotifier -> ConnectionWrapper
      // to perform a single serialized reconnect automatically when connected.
      await _ref
          .read(ConfigOptions.remoteDnsDomainStrategy.notifier)
          .update(restoreStrategy);

      if (!_disposed) {
        state = state.copyWith(
          isSwitching: false,
          autoSwitched: false,
          manualIpv4Override: isManual,
        );
        if (_ref.read(connectionNotifierProvider).valueOrNull ==
            const Connected()) {
          _scheduleHealthMonitor();
        }
      }
    } catch (e, st) {
      loggy.warning('failed switching to IPv4 mode', e, st);
      if (!_disposed) {
        state = state.copyWith(isSwitching: false);
      }
    } finally {
      _isSwitching = false;
    }
  }

  @override
  void dispose() {
    _disposed = true;
    _stopHealthMonitor();
    super.dispose();
  }
}
