import 'package:fpdart/fpdart.dart';
import 'package:hiddify/core/model/directories.dart';
import 'package:hiddify/core/utils/exception_handler.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/connection/data/connection_platform_source.dart';
import 'package:hiddify/features/connection/model/connection_failure.dart';
import 'package:hiddify/features/connection/model/connection_status.dart';

import 'package:hiddify/features/profile/data/profile_path_resolver.dart';
import 'package:hiddify/features/profile/data/single_node_proxy_default.dart';
import 'package:hiddify/singbox/model/singbox_config_option.dart';
import 'package:hiddify/singbox/model/singbox_status.dart';
import 'package:hiddify/singbox/service/singbox_service.dart';
import 'package:hiddify/utils/utils.dart';
import 'package:meta/meta.dart';

abstract interface class ConnectionRepository {
  SingboxConfigOption? get configOptionsSnapshot;

  TaskEither<ConnectionFailure, Unit> setup();
  Stream<ConnectionStatus> watchConnectionStatus();
  TaskEither<ConnectionFailure, Unit> connect(
    String fileName,
    String profileName,
    bool disableMemoryLimit,
    String? testUrl,
  );
  TaskEither<ConnectionFailure, Unit> disconnect();
  TaskEither<ConnectionFailure, Unit> reconnect(
    String fileName,
    String profileName,
    bool disableMemoryLimit,
    String? testUrl,
  );
}

class ConnectionRepositoryImpl with ExceptionHandler, InfraLogger implements ConnectionRepository {
  ConnectionRepositoryImpl({
    required this.directories,
    required this.singbox,
    required this.platformSource,
    required this.configOptionRepository,
    required this.profilePathResolver,
  });

  final Directories directories;
  final SingboxService singbox;
  final ConnectionPlatformSource platformSource;
  final ConfigOptionRepository configOptionRepository;
  final ProfilePathResolver profilePathResolver;

  SingboxConfigOption? _configOptionsSnapshot;
  @override
  SingboxConfigOption? get configOptionsSnapshot => _configOptionsSnapshot;

  bool _initialized = false;

  @override
  Stream<ConnectionStatus> watchConnectionStatus() {
    return singbox.watchStatus().map(
          (event) => switch (event) {
            SingboxStopped(:final alert?, :final message) => Disconnected(
                switch (alert) {
                  SingboxAlert.emptyConfiguration => ConnectionFailure.invalidConfig(message),
                  SingboxAlert.requestNotificationPermission => ConnectionFailure.missingNotificationPermission(message),
                  SingboxAlert.requestVPNPermission => ConnectionFailure.missingVpnPermission(message),
                  SingboxAlert.startCommandServer || SingboxAlert.createService || SingboxAlert.startService =>
                    (message != null &&
                            (message.toLowerCase().contains("operation not permitted") ||
                                message.toLowerCase().contains("permission denied") ||
                                message.toLowerCase().contains("access is denied") ||
                                message.toLowerCase().contains("configure tun interface")))
                        ? const ConnectionFailure.missingPrivilege()
                        : ConnectionFailure.unexpected(message),
                },
              ),
            SingboxStopped() => const Disconnected(),
            SingboxStarting() => const Connecting(),
            SingboxStarted() => const Connected(),
            SingboxStopping() => const Disconnecting(),
          },
        );
  }

  @visibleForTesting
  TaskEither<ConnectionFailure, SingboxConfigOption> getConfigOption() {
    return TaskEither<ConnectionFailure, SingboxConfigOption>.Do(
      ($) async {
        final options = await $(
          configOptionRepository.getFullSingboxConfigOption().mapLeft((l) => const InvalidConfigOption()),
        );

        return $(
          TaskEither(
            () async {
              // final geoip = geoAssetPathResolver.resolvePath(options.geoipPath);
              // final geosite =
              //     geoAssetPathResolver.resolvePath(options.geositePath);
              // if (!await File(geoip).exists() ||
              //     !await File(geosite).exists()) {
              //   return left(const ConnectionFailure.missingGeoAssets());
              // }
              return right(options);
            },
          ),
        );
      },
    ).handleExceptions(UnexpectedConnectionFailure.new);
  }

  @visibleForTesting
  TaskEither<ConnectionFailure, Unit> applyConfigOption(
    SingboxConfigOption options,
    String? testUrl,
  ) {
    return exceptionHandler(
      () {
        _configOptionsSnapshot = options;
        var newOptions = options;
        if (testUrl != null) {
          newOptions = options.copyWith(connectionTestUrl: testUrl);
        }
        return singbox.changeOptions(newOptions).mapLeft(InvalidConfigOption.new).run();
      },
      UnexpectedConnectionFailure.new,
    );
  }

  @override
  TaskEither<ConnectionFailure, Unit> setup() {
    if (_initialized) return TaskEither.of(unit);
    return exceptionHandler(
      () {
        loggy.debug("setting up singbox");
        return singbox
            .setup(
              directories,
              false,
            )
            .map((r) {
              _initialized = true;
              return r;
            })
            .mapLeft(UnexpectedConnectionFailure.new)
            .run();
      },
      UnexpectedConnectionFailure.new,
    );
  }

  @override
  TaskEither<ConnectionFailure, Unit> connect(
    String fileName,
    String profileName,
    bool disableMemoryLimit,
    String? testUrl,
  ) {
    return TaskEither<ConnectionFailure, Unit>.Do(
      ($) async {
        var options = await $(getConfigOption());
        loggy.info(
          "config options: ${options.format()}\nMemory Limit: ${!disableMemoryLimit}",
        );

        await $(
          TaskEither(() async {
            if (options.enableTun) {
              final hasPrivilege = await platformSource.checkPrivilege();
              if (!hasPrivilege) {
                loggy.warning("missing privileges for tun mode");
                return left(const MissingPrivilege());
              }
            }
            return right(unit);
          }),
        );
        await $(setup());
        await $(applyConfigOption(options, testUrl));
        await $(
          TaskEither(() async {
            try {
              final file = profilePathResolver.file(fileName);
              if (await file.exists()) {
                final content = await file.readAsString();
                final randomized = randomizePortHopping(content);
                if (randomized != content) {
                  await file.writeAsString(randomized);
                }
              }
            } catch (e, st) {
              loggy.warning("failed to randomize port hopping before start", e, st);
            }
            return right(unit);
          }),
        );
        return await $(
          singbox
              .start(
                profilePathResolver.file(fileName).path,
                profileName,
                disableMemoryLimit,
              )
              .mapLeft((err) {
                final errLower = err.toLowerCase();
                if (errLower.contains("operation not permitted") ||
                    errLower.contains("permission denied") ||
                    errLower.contains("configure tun interface")) {
                  return const MissingPrivilege();
                }
                return UnexpectedConnectionFailure(err);
              }),
        );
      },
    ).handleExceptions(UnexpectedConnectionFailure.new);
  }

  @override
  TaskEither<ConnectionFailure, Unit> disconnect() {
    return TaskEither<ConnectionFailure, Unit>.Do(
      ($) async {
        final options = await $(getConfigOption());

        await $(
          TaskEither(() async {
            if (options.enableTun) {
              final hasPrivilege = await platformSource.checkPrivilege();
              if (!hasPrivilege) {
                loggy.warning("missing privileges for tun mode");
                return left(const MissingPrivilege());
              }
            }
            return right(unit);
          }),
        );
        return await $(
          singbox.stop().mapLeft(UnexpectedConnectionFailure.new),
        );
      },
    ).handleExceptions(UnexpectedConnectionFailure.new);
  }

  @override
  TaskEither<ConnectionFailure, Unit> reconnect(
    String fileName,
    String profileName,
    bool disableMemoryLimit,
    String? testUrl,
  ) {
    return TaskEither<ConnectionFailure, Unit>.Do(
      ($) async {
        var options = await $(getConfigOption());
        loggy.info(
          "config options: ${options.format()}\nMemory Limit: ${!disableMemoryLimit}",
        );

        await $(
          TaskEither(() async {
            if (options.enableTun) {
              final hasPrivilege = await platformSource.checkPrivilege();
              if (!hasPrivilege) {
                loggy.warning("missing privileges for tun mode on reconnect");
                return left(const MissingPrivilege());
              }
            }
            return right(unit);
          }),
        );
        await $(setup());
        await $(applyConfigOption(options, testUrl));
        final configPath = profilePathResolver.file(fileName).path;
        return await $(
          TaskEither(() async {
            final restartResult = await singbox
                .restart(
                  configPath,
                  profileName,
                  disableMemoryLimit,
                )
                .run();
            if (restartResult.isRight()) {
              return restartResult;
            }
            final restartErr = restartResult.getLeft().getOrElse(() => "");
            final lowerErr = restartErr.toLowerCase();
            if (lowerErr.contains("instance not started") ||
                lowerErr.contains("instance not found")) {
              loggy.warning(
                "singbox restart reported [$restartErr], falling back to start",
              );
              return singbox
                  .start(
                    configPath,
                    profileName,
                    disableMemoryLimit,
                  )
                  .run();
            }
            return restartResult;
          }).mapLeft((err) {
            final errLower = err.toLowerCase();
            if (errLower.contains("operation not permitted") ||
                errLower.contains("permission denied") ||
                errLower.contains("configure tun interface")) {
              return const MissingPrivilege();
            }
            return UnexpectedConnectionFailure(err);
          }),
        );
      },
    ).handleExceptions(UnexpectedConnectionFailure.new);
  }
}
