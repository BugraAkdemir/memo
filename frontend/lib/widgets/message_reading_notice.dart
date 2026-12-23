import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../providers/message_reading_provider.dart';
import 'settings_dialog.dart';

/// Told once to somebody who had WhatsApp or mail connected before: no AI model
/// reads what others write to them any more, unless they switch it on.
class MessageReadingNotice extends ConsumerWidget {
  const MessageReadingNotice({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    if (ref.watch(messageReadingProvider).valueOrNull?.notice != true) {
      return const SizedBox.shrink();
    }
    final c = MemoTheme.of(context);
    void told() => unawaited(ref.read(messageReadingProvider.notifier).change('told', true));
    return Positioned(
      bottom: 88,
      left: 12,
      right: 12,
      child: Align(
        alignment: Alignment.bottomCenter,
        heightFactor: 1,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 480),
          child: Material(
            color: Colors.transparent,
            child: Container(
              padding: const EdgeInsets.fromLTRB(14, 12, 14, 8),
              decoration: BoxDecoration(
                color: c.bgElement,
                borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
                border: Border.all(color: c.borderSoft),
                boxShadow: MemoTheme.shadowLg,
              ),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Icon(Icons.shield_outlined, size: 18, color: MemoTheme.accent),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          L10n.t('message_reading_notice'),
                          style: TextStyle(fontSize: 13, height: 1.4, color: c.textMain),
                        ),
                      ),
                    ],
                  ),
                  Align(
                    alignment: Alignment.centerRight,
                    child: Wrap(
                      spacing: 4,
                      children: [
                        TextButton(
                          onPressed: () {
                            told();
                            unawaited(showDialog<void>(
                              context: context,
                              builder: (_) => const SettingsDialog(
                                initialTab: SettingsDialog.whatsAppTabIndex,
                              ),
                            ));
                          },
                          child: Text(L10n.t('message_reading_open')),
                        ),
                        TextButton(onPressed: told, child: Text(L10n.t('ok'))),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
