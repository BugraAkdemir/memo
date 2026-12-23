import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/desktop_alert.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/due_reminder.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/notice_card.dart';
import 'package:memo_flutter/widgets/reminder_card.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');
  List<Map<String, dynamic>> due = [];
  final answers = <String>[];
  bool fail = false;

  @override
  Future<List<Map<String, dynamic>>> getDueReminders() async => due;

  @override
  Future<void> answerReminder(String eventId, String start, {int? snoozeMinutes}) async {
    if (fail) throw Exception('no connection');
    answers.add('$eventId $start $snoozeMinutes');
    due = [];
  }
}

class _Alert extends DesktopAlert {
  _Alert(super.ref);
  final raised = <String>[];
  int cleared = 0;

  @override
  Future<void> raise({
    required String source,
    required String key,
    required String title,
    required String body,
  }) async =>
      raised.add(title);

  @override
  Future<void> clear(String source) async => cleared++;
}

Map<String, dynamic> _event(String id, String title, {int left = 20}) => {
      'id': id,
      'title': title,
      'start_time': '2026-12-24T10:00:00Z',
      'minutes_left': left,
    };

void main() {
  late _Api api;
  late _Alert alert;
  var opened = 0;

  Future<void> mount(WidgetTester tester) async {
    api = _Api();
    opened = 0;
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          desktopAlertProvider.overrideWith((ref) => alert = _Alert(ref)),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
        ],
        child: MaterialApp(
          home: Scaffold(
            body: Stack(
              children: [
                NoticeStack(children: [ReminderCard(onOpenCalendar: () => opened++)]),
              ],
            ),
          ),
        ),
      ),
    );
    await tester.pump();
  }

  Future<void> poll(WidgetTester tester) async {
    await tester.pump(const Duration(seconds: 20));
    await tester.pump();
    await tester.pump();
  }

  testWidgets('a due reminder stays until it is answered', (tester) async {
    await mount(tester);
    await poll(tester);
    expect(find.text(L10n.t('ok')), findsNothing);

    api.due = [_event('e1', 'Dentist')];
    await poll(tester);
    expect(find.text('Dentist'), findsOneWidget);
    expect(alert.raised, ['Dentist']);
    await poll(tester);
    expect(find.text('Dentist'), findsOneWidget);
    expect(alert.raised, ['Dentist'], reason: 'known already');

    await tester.tap(find.text(L10n.t('reminder_open_calendar')));
    expect(opened, 1);

    await tester.tap(find.text(L10n.t('reminder_snooze', {'n': '10'})));
    await tester.pump();
    await tester.pump();
    expect(api.answers, ['e1 2026-12-24T10:00:00Z 10']);
    expect(find.text('Dentist'), findsNothing);
    await poll(tester);

    // The ten minutes are over: it is news again.
    api.due = [_event('e1', 'Dentist', left: 10)];
    await poll(tester);
    expect(find.text('Dentist'), findsOneWidget);
    expect(alert.raised, ['Dentist', 'Dentist']);

    await tester.tap(find.text(L10n.t('ok')));
    await tester.pump();
    await tester.pump();
    expect(api.answers.last, 'e1 2026-12-24T10:00:00Z null');
    expect(find.text('Dentist'), findsNothing);
    await poll(tester);
    expect(alert.cleared, greaterThan(0));
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('several at once: the first one, and how many more', (tester) async {
    await tester.binding.setSurfaceSize(const Size(360, 640));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await mount(tester);
    api.due = [
      _event('e1', 'A meeting with a title that is much longer than the card is wide, twice over'),
      _event('e2', 'Dentist'),
      _event('e3', 'Call'),
    ];
    await poll(tester);
    expect(find.textContaining('A meeting'), findsOneWidget);
    expect(find.text('Dentist'), findsNothing);
    expect(find.text(L10n.t('reminder_more', {'n': '2'})), findsOneWidget);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('an answer that did not arrive leaves the reminder up', (tester) async {
    await mount(tester);
    api
      ..due = [_event('e1', 'Dentist')]
      ..fail = true;
    await poll(tester);
    await tester.tap(find.text(L10n.t('ok')));
    await tester.pump();
    expect(find.text('Dentist'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  test('the time is said in words that fit', () {
    String when(int left) => DueReminder.fromJson(_event('e', 't', left: left))!.when;
    expect(when(20), contains('20'));
    expect(when(0), startsWith(L10n.t('reminder_now', {'time': ''}).trim()));
    expect(when(-90), isNot(contains('90')));
    expect(DueReminder.fromJson({'id': 'e', 'start_time': 'no date'}), isNull);
  });
}
