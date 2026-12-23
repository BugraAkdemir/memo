import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/routine.dart';

void main() {
  test('the days are said as a person would', () {
    expect(routineDaysText([]), L10n.t('routines_every_day'));
    expect(routineDaysText([0, 1, 2, 3, 4, 5, 6]), L10n.t('routines_every_day'));
    expect(routineDaysText([1, 2, 3, 4, 5]), L10n.t('routines_weekdays'));
    expect(routineDaysText([6, 0]), L10n.t('routines_weekends'));
    // Sunday is 0 in the backend and comes last here.
    expect(
      routineDaysText([0, 3, 1]),
      '${L10n.t('day_short_mon')}, ${L10n.t('day_short_wed')}, ${L10n.t('day_short_sun')}',
    );
    expect(routineDaysText([1, 2, 3, 4, 6]), isNot(L10n.t('routines_weekdays')));
  });

  test('a time is said relative to today', () {
    final now = DateTime(2026, 12, 23, 15); // a Wednesday
    String when(DateTime t) => routineWhen(t, now: now);
    expect(when(DateTime(2026, 12, 23, 18, 5)), '${L10n.t('routines_today')} 18:05');
    expect(when(DateTime(2026, 12, 24, 8)), '${L10n.t('routines_tomorrow')} 08:00');
    expect(when(DateTime(2026, 12, 22, 23, 59)), '${L10n.t('routines_yesterday')} 23:59');
    expect(when(DateTime(2026, 12, 27, 8)), '${L10n.t('day_short_sun')} 08:00');
    expect(when(DateTime(2027, 1, 4, 8)), '04.01. 08:00');
  });

  test('what the backend sends is read without trusting it', () {
    expect(Routine.fromJson({'prompt': 'no id'}), isNull);
    final r = Routine.fromJson({
      'id': 'r1',
      'enabled': true,
      'prompt': 'plan',
      'schedule': {'time_of_day': '8:05', 'weekdays': [1, 5]},
      'context_source': {'type': 'whatsapp', 'whatsapp_jid': 'fam@g.us', 'whatsapp_name': 'Family'},
      'delivery_whatsapp': true,
      'whatsapp_target_jid': 'me@s.whatsapp.net',
      'whatsapp_target_self': true,
      'last_generated_at': '0001-01-01T00:00:00Z',
      'last_error': 'no model',
      'notice': 7,
    })!;
    expect(r.lastContentAt, isNull, reason: 'the zero time of the backend');
    expect(r.notice, '');
    expect(r.choices.hourAndMinute, (8, 5));
    expect(r.channelsText, 'Memo · WhatsApp');
    final update = r.choices.toUpdate(r.id);
    expect((update['context_source'] as Map)['whatsapp_jid'], 'fam@g.us');
    expect(update['whatsapp_target_jid'], 'me@s.whatsapp.net');
    expect(
      const RoutineChoices(prompt: 'p', timeOfDay: '25:00').hourAndMinute,
      isNull,
    );
  });
}
