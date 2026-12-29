import 'dart:io';

import 'package:fluentui_system_icons/fluentui_system_icons.dart';
import 'package:flutter/material.dart';
import 'package:gap/gap.dart';
import 'package:hiddify/core/localization/translations.dart';
import 'package:hiddify/core/router/router.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/config_option/overview/config_options_page.dart';
import 'package:hiddify/features/connection/data/connection_platform_source.dart';
import 'package:hiddify/features/connection/widget/missing_privilege_dialog.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hiddify/utils/utils.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';

class QuickSettingsModal extends HookConsumerWidget {
  const QuickSettingsModal({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final t = ref.watch(translationsProvider);
    final selectedMode = ref.watch(ConfigOptions.serviceMode);
    final mixedPort = ref.watch(ConfigOptions.mixedPort);

    return SingleChildScrollView(
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: SegmentedButton(
              segments: ServiceMode.choices
                  .map(
                    (e) => ButtonSegment(
                      value: e,
                      label: Text(
                        e.presentShort(t),
                        overflow: TextOverflow.ellipsis,
                      ),
                      tooltip: e.isExperimental ? t.settings.experimental : null,
                    ),
                  )
                  .toList(),
              selected: {selectedMode},
              onSelectionChanged: (newSet) async {
                final newMode = newSet.first;
                if (PlatformUtils.isDesktop && newMode == ServiceMode.tun) {
                  final hasPrivilege = await ConnectionPlatformSourceImpl().checkPrivilege();
                  if (!hasPrivilege) {
                    await ref.read(ConfigOptions.serviceMode.notifier).update(newMode);
                    if (context.mounted) {
                      await MissingPrivilegeDialog.show(context);
                    }
                    return;
                  }
                }
                await ref.read(ConfigOptions.serviceMode.notifier).update(newMode);
              },
            ),
          ),
          if (selectedMode == ServiceMode.aiMode)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
              child: Text(
                Platform.isMacOS
                    ? 'AI模式 (http://127.0.0.1:$mixedPort)：免 TUN 自动同步系统代理、launchctl / zsh 环境变量、Antigravity 与 Git，让 Codex / 反重力 / Claude / 终端走 HTTPS 代理'
                    : 'AI模式 (http://127.0.0.1:$mixedPort)：免 TUN 自动同步系统代理、用户环境变量、Antigravity 与 Git，让 Codex / 反重力 / Claude / PowerShell 走 HTTPS 代理',
                style: Theme.of(context).textTheme.bodySmall?.copyWith(
                      color: Theme.of(context).colorScheme.onSurfaceVariant,
                    ),
              ),
            ),
          const Gap(8),
          GestureDetector(
            onLongPress: () {
              ConfigOptionsRoute(section: ConfigOptionSection.fragment.name).go(context);
            },
            child: SwitchListTile(
              value: ref.watch(ConfigOptions.enableTlsFragment),
              onChanged: ref.watch(ConfigOptions.enableTlsFragment.notifier).update,
              title: Text(t.config.enableTlsFragment),
            ),
          ),
          // SwitchListTile(
          //   value: ref.watch(ConfigOptions.enableMux),
          //   onChanged: ref.watch(ConfigOptions.enableMux.notifier).update,
          //   title: Text(t.config.enableMux),
          // ),
          ListTile(
            title: Text(t.config.allOptions),
            trailing: const Icon(FluentIcons.chevron_right_24_regular),
            dense: true,
            onTap: () => const ConfigOptionsRoute().go(context),
          ),
          const Gap(16),
        ],
      ),
    );
  }
}
