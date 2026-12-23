import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/provider_models.dart';
import '../models/words_destination.dart';
import '../providers/chat_provider.dart';
import '../providers/only_this_computer_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/provider_provider.dart';

/// Where the words of the open chat go, ready to be shown.
class WordsDestinationInfo {
  final WordsDestination destination;

  /// The switch "Only on this computer" keeps them from going there.
  final bool blocked;

  /// False while it is not known who answers: nothing is claimed then.
  final bool known;

  const WordsDestinationInfo(this.destination, {this.blocked = false})
    : known = true;
  const WordsDestinationInfo.unknown()
    : destination = const WordsDestination.here(),
      blocked = false,
      known = false;

  bool get staysHere => destination.staysHere;

  String get _vendors => destination.vendors.join(', ');

  String get label => blocked
      ? L10n.t('dest_blocked')
      : destination.varies
          ? L10n.t('dest_varies')
          : staysHere
              ? L10n.t('dest_here')
              : L10n.t('dest_sent_to', {'vendor': _vendors});

  /// '' while it is not known.
  String get explanation => !known
      ? ''
      : blocked
      ? L10n.t('dest_blocked_tip', {'vendor': _vendors})
      : destination.varies
          ? L10n.t('dest_varies_tip')
          : staysHere
              ? L10n.t('dest_here_tip')
              : L10n.t('dest_sent_to_tip', {'vendor': _vendors});
}

/// Works out where the open chat's words go, and rebuilds the caller when that
/// changes.
WordsDestinationInfo watchWordsDestination(WidgetRef ref) {
  final providers = ref.watch(providerListProvider).valueOrNull ?? const [];
  final activeAnswer = ref.watch(activeProviderTypeProvider);
  final active = activeAnswer.valueOrNull ?? '';
  final onlyAnswer = ref.watch(onlyThisComputerProvider);
  final only = onlyAnswer.valueOrNull ?? const OnlyThisComputer();
  final cliAnswer = ref.watch(activeChatCLIProviderProvider);
  final model = active == kSubscriptionsProviderName
      ? providers.where((p) => p.name == active).firstOrNull?.model ?? ''
      : '';
  final destination = wordsDestination(
    providers: providers,
    activeProvider: active,
    cliType: cliAnswer.valueOrNull ?? '',
    orchestra: ref.watch(orchestraConfigProvider).valueOrNull,
    localModelHere: only.localModelHere,
    subscriptionVendor: model.isEmpty
        ? ''
        : ref.watch(subscriptionVendorProvider(model)).valueOrNull ?? '',
  );
  // "On this computer" is what an empty answer looks like as well: it is only said
  // once the backend has answered.
  if (destination.staysHere &&
      !(activeAnswer.hasValue && onlyAnswer.hasValue && cliAnswer.hasValue)) {
    return const WordsDestinationInfo.unknown();
  }
  // With the switch on, Auto Route only chooses among the models that are here.
  if (only.enabled && destination.varies) {
    return const WordsDestinationInfo(WordsDestination.here());
  }
  return WordsDestinationInfo(
    destination,
    blocked: only.enabled && !destination.staysHere,
  );
}

/// The small mark next to the model's name that says where the words go. A tap
/// explains it.
class WordsDestinationBadge extends ConsumerWidget {
  /// Only the icon; the text is in the explanation.
  final bool compact;
  const WordsDestinationBadge({super.key, this.compact = false});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final info = watchWordsDestination(ref);
    if (!info.known) return const SizedBox.shrink();
    final color = info.blocked
        ? MemoTheme.red
        : info.staysHere
            ? MemoTheme.green
            : c.textMuted;
    return Tooltip(
      message: compact ? '${info.label}\n${info.explanation}' : info.explanation,
      triggerMode: TooltipTriggerMode.tap,
      showDuration: const Duration(seconds: 6),
      child: Padding(
        padding: const EdgeInsets.only(right: 6),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              info.blocked
                  ? Icons.block
                  : info.staysHere
                      ? Icons.shield_outlined
                      : Icons.cloud_upload_outlined,
              size: 16,
              color: color,
              semanticLabel: compact ? info.label : null,
            ),
            if (!compact) ...[
              const SizedBox(width: 4),
              ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 170),
                child: Text(
                  info.label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w500,
                    color: color,
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
