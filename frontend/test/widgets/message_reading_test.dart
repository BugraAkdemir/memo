import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart' show apiClientProvider;
import 'package:memo_flutter/widgets/autonomy_panel.dart';
import 'package:memo_flutter/widgets/message_reading_notice.dart';
import 'package:memo_flutter/widgets/settings/message_reading_card.dart';

class _Api extends MemoApiClient {
  _Api(this.values) : super(baseUrl: 'http://127.0.0.1:1');
  final Map<String, dynamic> values;
  final patches = <Map<String, dynamic>>[];

  @override
  Future<Map<String, dynamic>> getMessageReading() async => Map.of(values);

  @override
  Future<Map<String, dynamic>> updateMessageReading(Map<String, dynamic> patch) async {
    patches.add(patch);
    values.addAll(patch);
    values['notice'] = false;
    return Map.of(values);
  }
}

/// Answers what the page with the reply switches asks for.
class _Replies implements HttpClientAdapter {
  _Replies(this.autonomy);
  final Map<String, dynamic> autonomy;

  @override
  Future<ResponseBody> fetch(RequestOptions options, Stream<Uint8List>? body, Future<void>? cancel) async {
    final Object answer = switch (options.path) {
      '/api/twin/state' => {
          'contacts': <Object>[],
          'projects': <Object>[],
          'preferences': {
            'timezone': 'Europe/Istanbul',
            'work_start': '09:00',
            'work_end': '18:00',
            'autonomy': autonomy,
          },
        },
      '/api/mail/accounts' => <Object>[],
      _ => {'ok': true},
    };
    return ResponseBody.fromString(jsonEncode(answer), 200, headers: {
      Headers.contentTypeHeader: [Headers.jsonContentType],
    });
  }

  @override
  void close({bool force = false}) {}
}

Future<_Api> _pump(WidgetTester tester, Widget child, Map<String, dynamic> values) async {
  L10n.setLocale(MemoLocale.en);
  tester.view.physicalSize = const Size(360, 740);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  final api = _Api(values);
  final container = ProviderContainer(overrides: [
    apiClientProvider.overrideWithValue(api),
    authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
  ]);
  addTearDown(container.dispose);
  final gate = container.listen(authGateProvider, (_, _) {});
  addTearDown(gate.close);
  await container.read(authGateProvider.future);
  await tester.pumpWidget(UncontrolledProviderScope(
    container: container,
    child: MaterialApp(home: Scaffold(body: child)),
  ));
  await tester.pumpAndSettle();
  return api;
}

void main() {
  testWidgets('WhatsApp: off by default, names the model, one switch', (tester) async {
    final api = await _pump(
      tester,
      const SingleChildScrollView(child: MessageReadingCard.whatsapp()),
      {'whatsapp_plans': false, 'whatsapp_reader': 'openai · gpt'},
    );
    expect(tester.widget<Switch>(find.byType(Switch)).value, isFalse);
    expect(find.text(L10n.t('message_reading_model', {'model': 'openai · gpt'})), findsOneWidget);
    await tester.tap(find.byType(Switch));
    await tester.pumpAndSettle();
    expect(api.patches, [
      {'whatsapp_plans': true},
    ]);
    expect(tester.widget<Switch>(find.byType(Switch)).value, isTrue);
  });

  testWidgets('mail: reading and remembering are two switches', (tester) async {
    final api = await _pump(
      tester,
      const SingleChildScrollView(child: MessageReadingCard.mail()),
      {'mail_ai': false, 'mail_memory': true},
    );
    expect(find.byType(Switch), findsNWidgets(2));
    expect(find.text(L10n.t('message_reading_local')), findsOneWidget);
    await tester.tap(find.byType(Switch).last);
    await tester.pumpAndSettle();
    expect(api.patches, [
      {'mail_memory': false},
    ]);
  });

  testWidgets('the notice is shown once and closes for good', (tester) async {
    final api = await _pump(tester, const Stack(children: [MessageReadingNotice()]), {'notice': true});
    expect(find.text(L10n.t('message_reading_notice')), findsOneWidget);
    await tester.tap(find.text(L10n.t('ok')));
    await tester.pumpAndSettle();
    expect(api.patches, [
      {'told': true},
    ]);
    expect(find.text(L10n.t('message_reading_notice')), findsNothing);
  });

  // Automatic replies and drafts were not switched off by the update and go on
  // reading: "Memo no longer lets a model read them" was untrue for these people.
  for (final (channel, name, title) in [
    ('mail', 'tab_mail', 'reply_mail_enable'),
    ('whatsapp', 'tab_whatsapp', 'auto_whatsapp'),
  ]) {
    testWidgets('with replies on for $channel the notice says so and leads to the switch', (tester) async {
      final api = await _pump(
        tester,
        const Stack(children: [MessageReadingNotice()]),
        {'notice': true, '${channel}_replies': true},
      );
      api.dio.httpClientAdapter = _Replies({'enabled': true, channel: true, 'mode': 'draft_only'});
      expect(find.text(L10n.t('message_reading_notice')), findsNothing);
      expect(
        find.text(L10n.t('message_reading_notice_replies', {'channels': L10n.t(name)})),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);

      await tester.tap(find.text(L10n.t('message_reading_open')));
      await tester.pumpAndSettle();
      expect(api.patches, [
        {'told': true},
      ]);
      await tester.scrollUntilVisible(
        find.text(L10n.t(title)),
        200,
        scrollable: find.descendant(of: find.byType(AutonomyPanel), matching: find.byType(Scrollable)).first,
      );
      final tile = find.ancestor(of: find.text(L10n.t(title)), matching: find.byType(SwitchListTile));
      expect(tester.widget<SwitchListTile>(tile).value, isTrue);
      // The page asks again every few seconds while it is open.
      await tester.pumpWidget(const SizedBox());
      await tester.pumpAndSettle();
    });
  }

  testWidgets('nothing to tell somebody who already knows', (tester) async {
    await _pump(tester, const Stack(children: [MessageReadingNotice()]), {'notice': false});
    expect(find.text(L10n.t('message_reading_notice')), findsNothing);
  });
}
