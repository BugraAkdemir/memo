import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/provider_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/providers/whatsapp_provider.dart';
import 'package:memo_flutter/widgets/chat_input.dart';

/// Chat c1 is open; switching works, sending does not.
class _Adapter implements HttpClientAdapter {
  final requested = <String>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    requested.add(o.path);
    ResponseBody json(Object body, [int status = 200]) =>
        ResponseBody.fromString(jsonEncode(body), status,
            headers: {Headers.contentTypeHeader: [Headers.jsonContentType]});
    switch (o.path) {
      case '/api/chats/active':
        return json({'id': 'c1'});
      case '/api/chats/switch':
      case '/api/whatsapp/chat-mode':
        return json({'ok': 'true'});
      case '/api/messages':
        return json(const []);
      case '/api/chats/turn':
        return json({'running': false});
      case '/api/chats/cli-provider':
        return json({'cli_provider': ''});
    }
    return json({'error': 'unauthorized'}, 401);
  }

  @override
  void close({bool force = false}) {}
}

class _Active extends ActiveProviderNotifier {
  @override
  Future<String> build() async => 'openai';
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late _Adapter adapter;
  late ProviderContainer container;

  Future<void> pump(WidgetTester tester) async {
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    adapter = _Adapter();
    client.dio.httpClientAdapter = adapter;
    container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      prefsProvider.overrideWithValue(prefs),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
      activeProviderTypeProvider.overrideWith(_Active.new),
    ]);
    addTearDown(container.dispose);
    await container.read(authGateProvider.future);
    await container.read(activeProviderTypeProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: const MaterialApp(
        home: Scaffold(
          body: Column(mainAxisAlignment: MainAxisAlignment.end, children: [ChatInput()]),
        ),
      ),
    ));
    await tester.pumpAndSettle();
  }

  String text(WidgetTester tester) =>
      tester.widget<TextField>(find.byType(TextField)).controller!.text;

  Future<void> open(WidgetTester tester, String id) async {
    final done = container.read(activeChatIdProvider.notifier).switchTo(id);
    await tester.pumpAndSettle();
    await done;
  }

  /// testWidgets that lets go of the providers inside the test: Flutter before
  /// 3.50 looks for waiting timers before the tear-downs run.
  void testInput(String name, Future<void> Function(WidgetTester tester) body) =>
      testWidgets(name, (tester) async {
        await body(tester);
        await tester.pumpWidget(const SizedBox());
        container.dispose();
      });

  testInput('a half-written message waits in its own chat', (tester) async {
    await pump(tester);
    await tester.enterText(find.byType(TextField), 'half a thought');
    await open(tester, 'c2');
    expect(text(tester), isEmpty);
    await tester.enterText(find.byType(TextField), 'something else');
    await open(tester, 'c1');
    expect(text(tester), 'half a thought');
    await open(tester, 'c2');
    expect(text(tester), 'something else');
  });

  testInput('a file chosen for one chat does not go along to another', (tester) async {
    await pump(tester);
    await open(tester, 'c2');
    container.read(chatDraftsProvider.notifier).state = {
      'c1': ComposerDraft(
        text: 'read this',
        fileBytes: Uint8List.fromList([1, 2, 3]),
        fileName: 'contract.pdf',
      ),
    };
    await open(tester, 'c1');
    expect(find.text('contract.pdf'), findsOneWidget);
    expect(text(tester), 'read this');
    await open(tester, 'c3');
    expect(find.text('contract.pdf'), findsNothing);
    await open(tester, 'c1');
    expect(find.text('contract.pdf'), findsOneWidget);
  });

  testInput('what could not be sent comes back into the composer', (tester) async {
    await pump(tester);
    await tester.enterText(find.byType(TextField), 'a message that took a while');
    await tester.tap(find.byIcon(Icons.send_rounded));
    await tester.pumpAndSettle();
    expect(adapter.requested, contains('/api/send/stream'));
    expect(text(tester), 'a message that took a while');
  });

  testInput('WhatsApp mode says that it cannot take a file and keeps it', (tester) async {
    await pump(tester);
    await open(tester, 'c2');
    container.read(chatDraftsProvider.notifier).state = {
      'c1': ComposerDraft(
        text: 'send this',
        fileBytes: Uint8List.fromList([1, 2, 3]),
        fileName: 'contract.pdf',
      ),
    };
    await open(tester, 'c1');
    final toggled = container.read(whatsAppChatModeProvider.notifier).toggle();
    await tester.pumpAndSettle();
    await toggled;
    expect(container.read(whatsAppChatModeProvider), isTrue);
    await tester.tap(find.byIcon(Icons.send_rounded));
    await tester.pump();
    expect(find.text(L10n.t('whatsapp_no_attachment')), findsOneWidget);
    expect(find.text('contract.pdf'), findsOneWidget);
    expect(text(tester), 'send this');
  });
}
