import 'package:flutter/material.dart';
import '../core/l10n.dart';
import 'briefing_content_editor.dart';
import 'timezone_picker.dart';

/// Morning briefing and pre-meeting note: two opt-in switches with their own
/// time choices, and the newest briefing cards. Cards are built locally, with a
/// model only when one is chosen; headings arrive as codes and are translated
/// here.
class BriefingPanel extends StatelessWidget {
  static const _leads = [5, 10, 15, 30, 60];

  final Map<String, dynamic> settings;
  final String timezone;

  /// How far [timezone] is ahead of UTC, null when unknown. When this device
  /// shows another time, its own zone is offered with one tap.
  final int? timezoneOffset;
  final ValueChanged<String>? onTimezone;
  final List<Map<String, dynamic>> briefings;
  final bool busy;
  final ValueChanged<Map<String, dynamic>> onSettings;
  final ValueChanged<String> onRead;

  /// Shown under the morning time: what the briefing holds, where it goes and
  /// which model writes it. The host supplies it because it needs the connected
  /// channels; the panel itself stays free of providers.
  final Widget? morningExtras;
  const BriefingPanel({
    super.key,
    required this.settings,
    this.timezone = '',
    this.timezoneOffset,
    this.onTimezone,
    required this.briefings,
    required this.busy,
    required this.onSettings,
    required this.onRead,
    this.morningExtras,
  });

  String get _time {
    final t = settings['morning_time'];
    return t is String && RegExp(r'^\d\d:\d\d$').hasMatch(t) ? t : '09:00';
  }

  int get _lead {
    final m = settings['pre_meeting_minutes'];
    return m is int && m > 0 ? m : 15;
  }

  // Everything already in the settings is kept: the editor below owns more keys
  // (sections, channels, model, ...) than this panel knows about.
  void _set(String key, Object value) => onSettings({
    ...settings,
    'morning': settings['morning'] == true,
    'morning_time': _time,
    'pre_meeting': settings['pre_meeting'] == true,
    'pre_meeting_minutes': _lead,
    key: value,
  });

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = theme.colorScheme;
    final times = briefingTimeOptions(_time);
    final leads = {..._leads, _lead}.toList()..sort();
    final offer = onTimezone == null || timezoneOffset == null
        ? null
        : timezoneToOffer(timezone, timezoneOffset);
    return Material(
      color: colors.surfaceContainerHighest.withValues(alpha: .4),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(14),
        side: BorderSide(color: colors.outlineVariant),
      ),
      clipBehavior: Clip.antiAlias,
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(Icons.wb_twilight_outlined, color: colors.primary),
                const SizedBox(width: 10),
                Text(
                  L10n.t('briefing_title'),
                  style: theme.textTheme.titleMedium,
                ),
              ],
            ),
            const SizedBox(height: 6),
            Text(L10n.t('briefing_help'), style: theme.textTheme.bodySmall),
            SwitchListTile(
              key: const ValueKey('briefing-morning'),
              contentPadding: EdgeInsets.zero,
              title: Text(L10n.t('briefing_morning_toggle')),
              value: settings['morning'] == true,
              onChanged: busy ? null : (v) => _set('morning', v),
            ),
            DropdownButtonFormField<String>(
              key: const ValueKey('briefing-time'),
              initialValue: _time,
              isExpanded: true,
              decoration: InputDecoration(
                labelText: L10n.t('briefing_morning_time'),
              ),
              items: [
                for (final t in times)
                  DropdownMenuItem(value: t, child: Text(t)),
              ],
              onChanged: busy
                  ? null
                  : (t) {
                      if (t != null) _set('morning_time', t);
                    },
            ),
            if (timezone.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 4, bottom: 4),
                child: Text(
                  L10n.t('briefing_timezone', {'tz': timezone}),
                  style: theme.textTheme.bodySmall,
                ),
              ),
            if (offer != null)
              TextButton.icon(
                key: const ValueKey('briefing-use-my-zone'),
                onPressed: busy ? null : () => onTimezone!(offer),
                icon: const Icon(Icons.schedule, size: 16),
                label: Text(L10n.t('briefing_use_my_zone', {'zone': offer})),
              ),
            if (morningExtras != null) ...[
              const SizedBox(height: 12),
              morningExtras!,
              const SizedBox(height: 8),
            ],
            SwitchListTile(
              key: const ValueKey('briefing-meeting'),
              contentPadding: EdgeInsets.zero,
              title: Text(L10n.t('briefing_meeting_toggle')),
              value: settings['pre_meeting'] == true,
              onChanged: busy ? null : (v) => _set('pre_meeting', v),
            ),
            DropdownButtonFormField<int>(
              key: const ValueKey('briefing-minutes'),
              initialValue: _lead,
              isExpanded: true,
              decoration: InputDecoration(
                labelText: L10n.t('briefing_meeting_minutes'),
              ),
              items: [
                for (final m in leads)
                  DropdownMenuItem(
                    value: m,
                    child: Text(L10n.t('briefing_minutes_value', {'m': '$m'})),
                  ),
              ],
              onChanged: busy
                  ? null
                  : (m) {
                      if (m != null) _set('pre_meeting_minutes', m);
                    },
            ),
            const SizedBox(height: 16),
            if (briefings.isEmpty)
              Text(L10n.t('briefing_empty'), style: theme.textTheme.bodySmall)
            else
              for (final b in briefings) _card(context, b),
          ],
        ),
      ),
    );
  }

  Widget _card(BuildContext context, Map<String, dynamic> b) {
    final theme = Theme.of(context);
    final unread = b['read'] != true;
    return ExpansionTile(
      key: PageStorageKey('briefing-${b['key']}'),
      tilePadding: EdgeInsets.zero,
      childrenPadding: const EdgeInsets.only(left: 4, bottom: 8),
      expandedCrossAxisAlignment: CrossAxisAlignment.start,
      leading: Icon(
        unread ? Icons.circle : Icons.circle_outlined,
        size: 10,
        color: unread ? theme.colorScheme.primary : null,
      ),
      title: Text(
        briefingCardTitle(b),
        style: unread ? theme.textTheme.titleSmall : theme.textTheme.bodyMedium,
      ),
      onExpansionChanged: (open) {
        if (open && unread) onRead('${b['key']}');
      },
      children: [BriefingCardBody(briefing: b)],
    );
  }
}

/// "Morning briefing · date" or "Meeting note · title".
String briefingCardTitle(Map<String, dynamic> b) => b['kind'] == 'meeting'
    ? L10n.t('briefing_meeting_title', {'title': '${b['title'] ?? ''}'})
    : L10n.t('briefing_morning_title', {'date': '${b['title'] ?? ''}'});

/// What a briefing or a meeting note says, without its title.
class BriefingCardBody extends StatelessWidget {
  final Map<String, dynamic> briefing;
  const BriefingCardBody({super.key, required this.briefing});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final b = briefing;
    final sections = (b['sections'] is List ? b['sections'] as List : const [])
        .whereType<Map>()
        .map((s) => Map<String, dynamic>.from(s))
        .toList();
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        if ('${b['summary'] ?? ''}'.isNotEmpty) ...[
          Text('${b['summary']}'),
          const SizedBox(height: 8),
        ],
        for (final s in sections) ...[
          Text(
            s['heading'] == 'custom'
                ? '${s['label'] ?? ''}'
                : L10n.t('briefing_h_${s['heading']}'),
            style: theme.textTheme.labelLarge,
          ),
          const SizedBox(height: 4),
          if (s['counts'] is Map && (s['counts'] as Map).isNotEmpty)
            Text(
              (s['counts'] as Map).entries
                  .map((e) => '${L10n.t('auto_state_${e.key}')}: ${e.value}')
                  .join(' · '),
            ),
          for (final item in (s['items'] is List ? s['items'] as List : const []))
            Padding(
              padding: const EdgeInsets.only(bottom: 2),
              child: Text('$item'),
            ),
          const SizedBox(height: 8),
        ],
      ],
    );
  }
}
