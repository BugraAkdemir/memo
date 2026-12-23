import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/calendar_event.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/screens/calendar_screen.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://fixture.invalid');

  List<Map<String, dynamic>> events = [];
  Map<String, dynamic> draft = {};
  bool fails = false;
  CalendarEvent? saved;
  bool savedAll = false;
  final deleted = <String>[];

  @override
  Future<List<Map<String, dynamic>>> getCalendarEvents({DateTime? from, DateTime? to}) async =>
      events;

  @override
  Future<void> saveCalendarEvent(CalendarEvent event, {bool all = false}) async {
    if (fails) throw Exception('disk full');
    saved = event;
    savedAll = all;
  }

  @override
  Future<void> deleteCalendarEvent(String id) async => deleted.add(id);

  @override
  Future<Map<String, dynamic>> draftCalendarEvent(String text) async => draft;
}

void main() {
  late _Api api;
  final today = DateTime.now();
  final noon = DateTime(today.year, today.month, today.day, 12);

  setUp(() => api = _Api());

  Future<void> mount(WidgetTester tester, {Size size = const Size(1000, 800)}) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
        ],
        child: const MaterialApp(home: CalendarScreen()),
      ),
    );
    await tester.pumpAndSettle();
  }

  Map<String, dynamic> lesson() => {
        'id': 's1@1',
        'series_id': 's1',
        'title': 'Piano',
        'start_time': isoWithOffset(noon),
        'description': 'Bring the book',
        'repeat': {'freq': 'weekly', 'interval': 1, 'days': [noon.weekday % 7]},
      };

  testWidgets('the month is there without events, with the way to add one', (tester) async {
    await mount(tester);
    expect(find.text('15'), findsOneWidget);
    expect(find.text(L10n.t('calendar_empty_desc')), findsOneWidget);
    expect(find.text(L10n.t('calendar_add_event')), findsOneWidget);
  });

  testWidgets('on a phone the day is below the month', (tester) async {
    api.events = [lesson()];
    await mount(tester, size: const Size(360, 900));
    expect(tester.takeException(), isNull);
    expect(
      tester.getTopLeft(find.text('Piano')).dy,
      greaterThan(tester.getBottomLeft(find.text('28')).dy),
    );
    expect(find.byTooltip(L10n.t('calendar_add_event_btn')), findsOneWidget);
  });

  testWidgets('an event opens to read and can be changed, one or all of a series', (tester) async {
    api.events = [lesson()];
    await mount(tester);
    await tester.tap(find.text('Piano'));
    await tester.pumpAndSettle();
    expect(find.byType(SelectableText), findsOneWidget);

    await tester.tap(find.text(L10n.t('edit')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('calendar_repeats')), findsNothing, reason: 'only this one is changed');
    await tester.enterText(find.widgetWithText(TextField, 'Piano'), 'Piano at home');
    await tester.tap(find.text(L10n.t('calendar_all_of_them')));
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('calendar_repeats')), findsOneWidget);
    await tester.tap(find.text(L10n.t('save')));
    await tester.pumpAndSettle();
    expect(api.saved!.id, 's1@1');
    expect(api.saved!.title, 'Piano at home');
    expect(api.saved!.description, 'Bring the book');
    expect(api.saved!.repeat!.days, [noon.weekday % 7]);
    expect(api.savedAll, isTrue);
  });

  testWidgets('deleting a repeating event asks which', (tester) async {
    api.events = [lesson()];
    await mount(tester);
    await tester.tap(find.byTooltip(L10n.t('calendar_delete_event')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('calendar_only_this')));
    await tester.pumpAndSettle();
    expect(api.deleted, ['s1@1']);

    await tester.tap(find.byTooltip(L10n.t('calendar_delete_event')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('calendar_all_of_them')));
    await tester.pumpAndSettle();
    expect(api.deleted, ['s1@1', 's1']);
  });

  testWidgets('a typed sentence becomes a form to confirm', (tester) async {
    api.draft = {
      'title': 'Dentist',
      'start_time': isoWithOffset(noon),
      'time_guessed': true,
    };
    await mount(tester);
    await tester.enterText(find.byType(TextField), 'dentist tomorrow');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await tester.pumpAndSettle();
    expect(api.saved, isNull, reason: 'nothing is added before the person says so');
    expect(find.text(L10n.t('calendar_quick_guessed')), findsOneWidget);

    final add = find.descendant(
      of: find.byType(AlertDialog),
      matching: find.text(L10n.t('calendar_add')),
    );
    api.fails = true;
    await tester.tap(add);
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('calendar_add_error', {'e': 'disk full'})), findsOneWidget);

    api.fails = false;
    await tester.tap(add);
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(api.saved!.title, 'Dentist');
    expect(api.saved!.start, noon);
    expect(api.saved!.repeat, isNull);
  });
}
