import '../core/l10n.dart';

/// Sunday is 0, as in the backend; shown Monday first.
const routineDayOrder = [1, 2, 3, 4, 5, 6, 0];

const _dayKeys = [
  'day_short_sun',
  'day_short_mon',
  'day_short_tue',
  'day_short_wed',
  'day_short_thu',
  'day_short_fri',
  'day_short_sat',
];

String routineDayName(int day) => L10n.t(_dayKeys[day]);

/// "Every day", "Weekdays", "Weekends" or "Mon, Wed". No days means every day.
String routineDaysText(Iterable<int> days) {
  final set = days.where((d) => d >= 0 && d <= 6).toSet();
  if (set.isEmpty || set.length == 7) return L10n.t('routines_every_day');
  final weekend = set.contains(0) && set.contains(6);
  if (set.length == 5 && !set.contains(0) && !set.contains(6)) {
    return L10n.t('routines_weekdays');
  }
  if (set.length == 2 && weekend) return L10n.t('routines_weekends');
  return routineDayOrder.where(set.contains).map(routineDayName).join(', ');
}

/// "today 08:00", "tomorrow 08:00", "Mon 08:00" within a week, else "24.12. 08:00".
String routineWhen(DateTime at, {DateTime? now}) {
  final t = at.toLocal();
  final today = now ?? DateTime.now();
  String two(int n) => n.toString().padLeft(2, '0');
  final time = '${two(t.hour)}:${two(t.minute)}';
  // Whole days between the dates; UTC keeps a clock change out of it.
  final days = DateTime.utc(t.year, t.month, t.day)
      .difference(DateTime.utc(today.year, today.month, today.day))
      .inDays;
  final day = switch (days) {
    0 => L10n.t('routines_today'),
    1 => L10n.t('routines_tomorrow'),
    -1 => L10n.t('routines_yesterday'),
    > 1 && < 7 => routineDayName(t.weekday % 7),
    _ => '${two(t.day)}.${two(t.month)}.',
  };
  return '$day $time';
}

String _text(Object? v) => v is String ? v : '';

/// Null for a missing time and for the zero time of the backend (year 1).
DateTime? _time(Object? v) {
  final t = v is String ? DateTime.tryParse(v) : null;
  return t == null || t.year < 2000 ? null : t;
}

List<int> _days(Object? v) =>
    v is List ? v.whereType<num>().map((d) => d.toInt()).toList() : const [];

Map<String, dynamic> _map(Object? v) =>
    v is Map ? Map<String, dynamic>.from(v) : const {};

/// What the person decides about a routine: the confirmation card and the edit
/// form both work on this.
class RoutineChoices {
  const RoutineChoices({
    required this.prompt,
    required this.timeOfDay,
    this.weekdays = const [],
    this.contextSourceType = 'none',
    this.sourceJid = '',
    this.sourceName = '',
    this.deliveryWhatsApp = false,
    this.targetJid = '',
    this.targetName = '',
    this.deliveryTelegram = false,
    this.autoApproveTools = false,
  });

  final String prompt;

  /// "HH:MM", or whatever else came in; see [hourAndMinute].
  final String timeOfDay;

  /// Empty for every day.
  final List<int> weekdays;
  final String contextSourceType;

  /// The WhatsApp chat that is read.
  final String sourceJid;
  final String sourceName;
  final bool deliveryWhatsApp;

  /// The WhatsApp chat the result goes to.
  final String targetJid;
  final String targetName;
  final bool deliveryTelegram;
  final bool autoApproveTools;

  bool get readsWhatsApp => contextSourceType == 'whatsapp';

  (int, int)? get hourAndMinute {
    final m = RegExp(r'^(\d{1,2}):(\d{2})$').firstMatch(timeOfDay.trim());
    if (m == null) return null;
    final h = int.parse(m.group(1)!), min = int.parse(m.group(2)!);
    return h < 24 && min < 60 ? (h, min) : null;
  }

  factory RoutineChoices.fromDraft(Map<String, dynamic> draft) => RoutineChoices(
        prompt: _text(draft['prompt']),
        timeOfDay: _text(draft['time_of_day']),
        weekdays: _days(draft['weekdays']),
        contextSourceType: _text(draft['context_source_type']),
        sourceJid: _text(draft['whatsapp_source_jid']),
        sourceName: _text(draft['whatsapp_source_name']),
        deliveryWhatsApp: draft['delivery_whatsapp'] == true,
        deliveryTelegram: draft['delivery_telegram'] == true,
      );

  /// [draft] with the choices of the person in it, for POST /api/routines.
  Map<String, dynamic> toDraft(Map<String, dynamic> draft) => {
        ...draft,
        'prompt': prompt,
        'time_of_day': timeOfDay,
        'weekdays': weekdays,
        'whatsapp_source_jid': sourceJid,
        'whatsapp_source_name': sourceName,
        'whatsapp_target_name': targetName,
        'delivery_whatsapp': deliveryWhatsApp,
        'delivery_telegram': deliveryTelegram,
      };

  /// The changed fields for PUT /api/routines/{id}; the backend keeps the rest.
  Map<String, dynamic> toUpdate(String id) => {
        'id': id,
        'prompt': prompt,
        'schedule': {'time_of_day': timeOfDay, 'weekdays': weekdays},
        'context_source': {
          'type': contextSourceType,
          'whatsapp_jid': sourceJid,
          'whatsapp_name': sourceName,
        },
        'delivery_whatsapp': deliveryWhatsApp,
        'whatsapp_target_jid': targetJid,
        'whatsapp_target_name': targetName,
        'delivery_telegram': deliveryTelegram,
        'auto_approve_tools': autoApproveTools,
      };
}

/// A saved routine, from GET /api/routines.
class Routine {
  const Routine({
    required this.id,
    required this.enabled,
    required this.choices,
    this.targetSelf = false,
    this.nextRun,
    this.running = false,
    this.lastContent = '',
    this.lastContentAt,
    this.lastError = '',
    this.lastAttemptAt,
    this.nextAttemptAt,
    this.missedAt,
    this.notice = '',
  });

  final String id;
  final bool enabled;
  final RoutineChoices choices;

  /// The result goes to the person's own WhatsApp chat.
  final bool targetSelf;
  final DateTime? nextRun;
  final bool running;
  final String lastContent;
  final DateTime? lastContentAt;

  /// Why the last run did not work, empty after one that did.
  final String lastError;
  final DateTime? lastAttemptAt;

  /// When a failed run is tried again; null when it is not.
  final DateTime? nextAttemptAt;

  /// The time that went by while Memo was not running.
  final DateTime? missedAt;

  /// 'ready' or 'failed' until the person has seen it.
  final String notice;

  static Routine? fromJson(Map<String, dynamic> j) {
    final id = _text(j['id']);
    if (id.isEmpty) return null;
    final schedule = _map(j['schedule']);
    final source = _map(j['context_source']);
    final type = _text(source['type']);
    return Routine(
      id: id,
      enabled: j['enabled'] == true,
      choices: RoutineChoices(
        prompt: _text(j['prompt']),
        timeOfDay: _text(schedule['time_of_day']),
        weekdays: _days(schedule['weekdays']),
        contextSourceType: type.isEmpty ? 'none' : type,
        sourceJid: _text(source['whatsapp_jid']),
        sourceName: _text(source['whatsapp_name']),
        deliveryWhatsApp: j['delivery_whatsapp'] == true,
        targetJid: _text(j['whatsapp_target_jid']),
        targetName: _text(j['whatsapp_target_name']),
        deliveryTelegram: j['delivery_telegram'] == true,
        autoApproveTools: j['auto_approve_tools'] == true,
      ),
      targetSelf: j['whatsapp_target_self'] == true,
      nextRun: _time(j['next_run']),
      running: j['running'] == true,
      lastContent: _text(j['last_generated_content']),
      lastContentAt: _time(j['last_generated_at']),
      lastError: _text(j['last_error']),
      lastAttemptAt: _time(j['last_attempt_at']),
      nextAttemptAt: _time(j['next_attempt_at']),
      missedAt: _time(j['missed_at']),
      notice: _text(j['notice']),
    );
  }

  /// "Weekdays 18:00".
  String get scheduleText => '${routineDaysText(choices.weekdays)} ${choices.timeOfDay}';

  /// Where the result can be read: "Memo · WhatsApp (Family) · Telegram".
  String get channelsText => [
        'Memo',
        if (choices.deliveryWhatsApp)
          targetSelf || choices.targetName.isEmpty ? 'WhatsApp' : 'WhatsApp (${choices.targetName})',
        if (choices.deliveryTelegram) 'Telegram',
      ].join(' · ');
}

/// Where a result can be sent besides the app, from GET /api/routines/channels.
class RoutineChannels {
  const RoutineChannels({this.whatsApp = false, this.whatsAppSelfJid = '', this.telegram = false});

  final bool whatsApp;
  final String whatsAppSelfJid;
  final bool telegram;

  factory RoutineChannels.fromJson(Map<String, dynamic> j) => RoutineChannels(
        whatsApp: j['whatsapp'] == true,
        whatsAppSelfJid: _text(j['whatsapp_self_jid']),
        telegram: j['telegram'] == true,
      );
}
