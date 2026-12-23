import 'package:flutter/material.dart';

import '../core/l10n.dart';

/// Common zones to pick from, and the zone to suggest for a given UTC offset in
/// minutes (the device only exposes an offset, not an IANA name).
const setupTimezones = [
  'UTC',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Athens',
  'Europe/Istanbul',
  'Asia/Dubai',
  'Asia/Kolkata',
  'Asia/Tokyo',
  'America/New_York',
  'America/Chicago',
  'America/Los_Angeles',
];

const _zoneByOffsetMinutes = {
  0: 'UTC',
  60: 'Europe/Berlin',
  120: 'Europe/Athens',
  180: 'Europe/Istanbul',
  240: 'Asia/Dubai',
  330: 'Asia/Kolkata',
  540: 'Asia/Tokyo',
  -300: 'America/New_York',
  -360: 'America/Chicago',
  -480: 'America/Los_Angeles',
};

/// The zone that matches this device's current UTC offset, if we know one.
String? suggestedTimezone([Duration? offset]) =>
    _zoneByOffsetMinutes[(offset ?? DateTime.now().timeZoneOffset).inMinutes];

/// The zone to offer when this device shows another time than [current], which
/// is [offsetMinutes] ahead of UTC (null: unknown, compare the names).
String? timezoneToOffer(String current, int? offsetMinutes) {
  final suggestion = suggestedTimezone();
  if (current.isEmpty || suggestion == null || suggestion == current) return null;
  if (offsetMinutes == DateTime.now().timeZoneOffset.inMinutes) return null;
  return suggestion;
}

/// What to save for a zone picked with [TimezonePicker].
Map<String, dynamic> timezonePreferences(String zone) => {
      'timezone': zone,
      'timezone_set': zone.isNotEmpty,
    };

/// The zone Memo reads times in. By default the one of the computer Memo runs
/// on; choosing it again hands an empty string to [onChanged].
class TimezonePicker extends StatelessWidget {
  /// The twin preferences, which hold `timezone` and `timezone_set`.
  final Map<String, dynamic> preferences;
  final int? offsetMinutes;
  final bool enabled;
  final ValueChanged<String> onChanged;

  const TimezonePicker({
    super.key,
    required this.preferences,
    this.offsetMinutes,
    required this.enabled,
    required this.onChanged,
  });

  @override
  Widget build(BuildContext context) {
    final current = '${preferences['timezone'] ?? 'UTC'}';
    // An older backend does not know the computer's own zone.
    final known = preferences['timezone_set'] is bool;
    final follows = preferences['timezone_set'] == false;
    final value = follows ? '' : current;
    final zones = {...setupTimezones, if (value.isNotEmpty) value};
    final offer = timezoneToOffer(current, offsetMinutes);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        DropdownButtonFormField<String>(
          key: ValueKey('setup_timezone_$current'),
          initialValue: value,
          isExpanded: true,
          items: [
            if (known)
              DropdownMenuItem(
                value: '',
                child: Text(
                  follows && current.isNotEmpty
                      ? L10n.t('timezone_computer_named', {'zone': current})
                      : L10n.t('timezone_computer'),
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            for (final z in zones) DropdownMenuItem(value: z, child: Text(z)),
          ],
          onChanged: !enabled
              ? null
              : (v) {
                  if (v != null && v != value) onChanged(v);
                },
        ),
        if (offer != null) ...[
          const SizedBox(height: 8),
          TextButton.icon(
            key: const Key('setup_timezone_suggest'),
            onPressed: !enabled ? null : () => onChanged(offer),
            icon: const Icon(Icons.schedule, size: 16),
            label: Text(L10n.t('setup_timezone_suggest', {'zone': offer})),
          ),
        ],
      ],
    );
  }
}
