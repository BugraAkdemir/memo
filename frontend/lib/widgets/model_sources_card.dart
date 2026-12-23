import 'package:flutter/material.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import 'settings_dialog.dart';
import 'setup/model_store_dialog.dart';

/// The ways to get a model that answers.
enum ModelSource { local, apiKey, subscription, cliAgent }

/// Opens the place where [source] is set up. For the chat; inside Settings the
/// page is changed instead.
Future<void> openModelSource(BuildContext context, ModelSource source) {
  if (source == ModelSource.local) return showSetupModelStore(context);
  return showDialog<void>(
    context: context,
    builder: (_) => SettingsDialog(initialTab: SettingsDialog.tabOf(source)),
  );
}

/// The four ways side by side, one sentence each, with what happens to the
/// person's words. [current] is the one the page around it is about.
class ModelSourcesCard extends StatelessWidget {
  final ModelSource? current;
  final ValueChanged<ModelSource> onOpen;

  const ModelSourcesCard({super.key, this.current, required this.onOpen});

  static const _rows = [
    (ModelSource.local, 'source_local', Icons.computer_outlined),
    (ModelSource.apiKey, 'source_api', Icons.key_outlined),
    (ModelSource.subscription, 'source_subs', Icons.card_membership_outlined),
    (ModelSource.cliAgent, 'source_cli', Icons.terminal_rounded),
  ];

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 14, 14, 6),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            L10n.t('source_title'),
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: c.textMain,
            ),
          ),
          const SizedBox(height: 6),
          for (final (source, key, icon) in _rows)
            _row(c, source, key, icon),
        ],
      ),
    );
  }

  Widget _row(ThemeColors c, ModelSource source, String key, IconData icon) {
    final isCurrent = source == current;
    final here = source == ModelSource.local;
    final placeColor = here ? MemoTheme.green : c.textMuted;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(icon, size: 18, color: isCurrent ? MemoTheme.accent : c.textDim),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  L10n.t(key),
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                    color: isCurrent ? MemoTheme.accent : c.textMain,
                  ),
                ),
                const SizedBox(height: 2),
                Text(
                  L10n.t('${key}_desc'),
                  style: TextStyle(fontSize: 12, height: 1.35, color: c.textDim),
                ),
                const SizedBox(height: 3),
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(
                      here ? Icons.shield_outlined : Icons.cloud_upload_outlined,
                      size: 13,
                      color: placeColor,
                    ),
                    const SizedBox(width: 4),
                    Expanded(
                      child: Text(
                        L10n.t(here ? 'source_here' : 'source_sent_to_vendor'),
                        style: TextStyle(fontSize: 11.5, color: placeColor),
                      ),
                    ),
                  ],
                ),
                if (!isCurrent)
                  TextButton(
                    key: Key('model_source_${source.name}'),
                    onPressed: () => onOpen(source),
                    style: TextButton.styleFrom(
                      padding: EdgeInsets.zero,
                      minimumSize: const Size(0, 36),
                      alignment: Alignment.centerLeft,
                    ),
                    child: Text(L10n.t('${key}_btn')),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
