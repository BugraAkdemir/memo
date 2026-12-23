import '../core/l10n.dart';

/// A routine to start from: it fills the form, the person changes and saves it.
class RoutineExample {
  const RoutineExample(this.key, this.time, {this.weekdays = const [], required this.reads});

  /// Of its texts: routines_example_<key>_title, _desc and _prompt.
  final String key;
  final String time;

  /// Empty for every day.
  final List<int> weekdays;

  /// What Memo looks at first, one of the backend's context sources.
  final String reads;

  String get title => L10n.t('routines_example_${key}_title');
  String get description => L10n.t('routines_example_${key}_desc');

  /// The same shape as a description Memo has understood.
  Map<String, dynamic> toDraft() => {
        'prompt': L10n.t('routines_example_${key}_prompt'),
        'time_of_day': time,
        'weekdays': weekdays,
        'context_source_type': reads,
        'needs_agent_mode': false,
        'delivery_whatsapp': false,
        'delivery_telegram': false,
      };
}

const routineExamples = [
  RoutineExample('morning', '08:00', reads: 'calendar'),
  RoutineExample('evening', '21:00', reads: 'calendar'),
  RoutineExample('week', '18:00', weekdays: [0], reads: 'insight'),
];
