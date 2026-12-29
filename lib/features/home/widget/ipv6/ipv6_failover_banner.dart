import 'package:flutter/material.dart';
import 'package:flutter_hooks/flutter_hooks.dart';
import 'package:hiddify/features/config_option/data/config_option_repository.dart';
import 'package:hiddify/features/home/widget/ipv6/ipv6_failover_notifier.dart';
import 'package:hiddify/singbox/model/singbox_config_enum.dart';
import 'package:hooks_riverpod/hooks_riverpod.dart';

class Ipv6FailoverBanner extends HookConsumerWidget {
  const Ipv6FailoverBanner({super.key});

  static const Color statusGreenDark = Color(0xFF4ADE80);
  static const Color statusGreenLight = Color(0xFF16A34A);
  static const Color warningOrange = Color(0xFFFFA726);

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(ipv6FailoverNotifierProvider);
    final strategy = ref.watch(ConfigOptions.remoteDnsDomainStrategy);
    final isHovered = useState(false);
    final isPinnedByTap = useState(false);

    if (!state.isReady) {
      return const SizedBox.shrink();
    }

    final isExpanded = isHovered.value || isPinnedByTap.value;
    final isIpv6Mode = strategy == DomainStrategy.ipv6Only;
    final theme = Theme.of(context);
    final isDark = theme.brightness == Brightness.dark;
    final greenColor = isDark ? statusGreenDark : statusGreenLight;

    final modeColor = (!isIpv6Mode && state.ipv4Unreachable)
        ? warningOrange
        : greenColor;

    final modeText = state.isSwitching
        ? '当前模式：切换中...'
        : '当前模式：${isIpv6Mode ? 'ipv6' : 'ipv4'}（点击切换）';

    final greenStyle = theme.textTheme.bodySmall?.copyWith(
      height: 1.4,
      color: greenColor,
      fontWeight: FontWeight.w500,
    );

    return MouseRegion(
      cursor: SystemMouseCursors.click,
      onEnter: (_) => isHovered.value = true,
      onExit: (_) {
        isHovered.value = false;
        isPinnedByTap.value = false;
      },
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 260),
        child: Card(
          margin: EdgeInsets.zero,
          elevation: 12,
          shadowColor: Colors.transparent,
          shape: RoundedRectangleBorder(
            side: BorderSide(color: theme.colorScheme.outlineVariant),
            borderRadius: BorderRadius.circular(16),
          ),
          clipBehavior: Clip.antiAlias,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                GestureDetector(
                  behavior: HitTestBehavior.opaque,
                  onTap: () => isPinnedByTap.value = !isPinnedByTap.value,
                  child: Text(
                    '[IPV6焚决已备]',
                    style: theme.textTheme.titleMedium,
                  ),
                ),
                AnimatedSize(
                  duration: const Duration(milliseconds: 220),
                  curve: Curves.easeOutCubic,
                  alignment: Alignment.topLeft,
                  child: isExpanded
                      ? Padding(
                          padding: const EdgeInsets.only(top: 6),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Text('本地ipv6：通', style: greenStyle),
                              Text('远程ipv6：通', style: greenStyle),
                              Material(
                                color: Colors.transparent,
                                child: InkWell(
                                  borderRadius: BorderRadius.circular(6),
                                  onTap: state.isSwitching
                                      ? null
                                      : () => ref
                                          .read(
                                            ipv6FailoverNotifierProvider
                                                .notifier,
                                          )
                                          .toggleMode(),
                                  child: Padding(
                                    padding:
                                        const EdgeInsets.symmetric(vertical: 2),
                                    child: Text(
                                      modeText,
                                      style:
                                          theme.textTheme.bodySmall?.copyWith(
                                        height: 1.4,
                                        color: modeColor,
                                        fontWeight: FontWeight.w600,
                                      ),
                                    ),
                                  ),
                                ),
                              ),
                              Text(
                                '提示：当断网时会自动切换ipv6',
                                style: theme.textTheme.bodySmall?.copyWith(
                                  height: 1.35,
                                  color: theme.colorScheme.onSurfaceVariant,
                                ),
                              ),
                            ],
                          ),
                        )
                      : const SizedBox.shrink(),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
