import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../models/provider_config.dart';
import '../models/provider_models.dart';
import '../providers/chat_provider.dart';
import '../providers/only_this_computer_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/tasklist_provider.dart';
import '../providers/whatsapp_provider.dart';
import 'chat_model_selection.dart';
import 'model_picker.dart';

/// Whether an answer ended in an error. The backend saves one as a last
/// paragraph that starts with a warning sign, after whatever had arrived. A model
/// ends a good answer with a warning too, but with bold words in it, which Memo's
/// own sentences never have.
bool isFailedAnswer(ChatMessage message) {
  if (!message.isAssistant) return false;
  final last = message.content.trim().split('\n\n').last;
  return (last.startsWith('⚠️') || last.startsWith('⏱️')) && !last.contains('**');
}

/// Between the conversation and the message box, when the last answer failed:
/// asks the same question again with a model the person picks. The reason of the
/// failure stands in the answer above it.
class FailedAnswerCard extends ConsumerWidget {
  const FailedAnswerCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final messages = ref.watch(messagesProvider).valueOrNull ?? const [];
    if (messages.isEmpty || !isFailedAnswer(messages.last)) {
      return const SizedBox.shrink();
    }
    final chatId = ref.watch(activeChatIdProvider).valueOrNull ?? '';
    if (chatId.isEmpty ||
        ref.watch(chatBusyProvider) ||
        ref.watch(incognitoProvider) ||
        // These answer with models of their own choice.
        ref.watch(whatsAppChatModeProvider) ||
        ref.watch(chatTaskForProvider(chatId)) != null ||
        ref.watch(orchestraConfigProvider).valueOrNull?.enabled == true) {
      return const SizedBox.shrink();
    }
    // Known by the time somebody taps: the list must not offer what is blocked.
    final onlyHere =
        ref.watch(onlyThisComputerProvider).valueOrNull?.enabled ?? false;
    final c = MemoTheme.of(context);
    return Padding(
      key: const Key('failedAnswerCard'),
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
      child: Wrap(
        spacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          Text(
            L10n.t('failed_answer_title'),
            style: TextStyle(fontSize: 12.5, color: c.textDim),
          ),
          Builder(
            builder: (buttonContext) => TextButton.icon(
              onPressed: () =>
                  _tryAnotherModel(buttonContext, ref, chatId, onlyHere),
              icon: const Icon(Icons.swap_horiz, size: 18),
              label: Text(L10n.t('failed_answer_other_model')),
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _tryAnotherModel(
    BuildContext context,
    WidgetRef ref,
    String chatId,
    bool onlyHere,
  ) async {
    final box = context.findRenderObject() as RenderBox;
    final anchor = box.localToGlobal(Offset.zero) & box.size;
    final muted = MemoTheme.of(context).textMuted;
    final api = ref.read(apiClientProvider);
    final errors = ref.read(errorMessageProvider.notifier);
    try {
      final active = await api.getActiveProvider();
      final providers = [
        for (final p in await api.getProviders())
          // An agent on the computer is not another model for the same question.
          if (!ProviderDefaults.isCLIType(p.type) &&
              (!onlyHere || p.onThisComputer))
            p,
      ];
      var subscriptionModels = const <ProviderModel>[];
      if (providers.any((p) => p.enabled && p.name == kSubscriptionsProviderName)) {
        try {
          final list = await api.listProviderModels(kSubscriptionsProviderName);
          subscriptionModels = list.models;
        } catch (e) {
          debugPrint('failed_answer: subscription models unavailable: $e');
        }
      }
      if (!context.mounted) return;
      final picked = await showModelPicker(
        context: context,
        anchor: anchor,
        entries: chatModelPickerEntries(
          providers: providers,
          subscriptionModels: subscriptionModels,
          activeProvider: active,
          mutedColor: muted,
        ),
      );
      if (picked == null || !context.mounted) return;
      final provider = await selectNonCLIChatModel(api, picked, chatId: chatId);
      if (!context.mounted) return;
      await ref.read(activeProviderTypeProvider.notifier).setActive(provider);
      if (!context.mounted) return;
      ref.invalidate(activeChatCLIProviderProvider);
      ref.invalidate(providerListProvider);

      // The person may have gone to another chat or written on meanwhile.
      final shown =
          ref.read(messagesProvider).valueOrNull ?? const <ChatMessage>[];
      if (ref.read(activeChatIdProvider).valueOrNull != chatId ||
          shown.isEmpty ||
          !isFailedAnswer(shown.last)) {
        return;
      }
      // The new answer takes the place of the failed one; the picture or document
      // of the question goes out with it again.
      await ref.read(messagesProvider.notifier).askAgain(shown.length - 1);
    } catch (e) {
      errors.state = L10n.t('switch_failed', {
        'e': FriendlyError.describeGeneric(e),
      });
    }
  }
}
