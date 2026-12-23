import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/data_notice_card.dart';

class _Adapter implements HttpClientAdapter {
  _Adapter(this.notices);

  final List<Map<String, Object?>> notices;
  final dismissed = <Object?>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? r, Future<void>? c) async {
    if (o.path == '/api/notices/dismiss') dismissed.add((o.data as Map)['id']);
    return ResponseBody.fromString(
      jsonEncode(o.path == '/api/notices' ? notices : {'ok': true}),
      200,
      headers: {Headers.contentTypeHeader: [Headers.jsonContentType]},
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  testWidgets('a reset settings file is explained until it is closed', (tester) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final adapter = _Adapter([
      {'id': 'x', 'kind': 'something_newer'},
      {'id': 'config:1', 'kind': 'config_reset', 'path': '/data/config.yaml.broken-1'},
    ]);
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = adapter;
    final container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    addTearDown(container.dispose);
    await container.read(authGateProvider.future);
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: const MaterialApp(home: Scaffold(body: Stack(children: [DataNoticeCard()]))),
    ));
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(
      find.text(L10n.t('notice_config_reset', {'path': '/data/config.yaml.broken-1'})),
      findsOneWidget,
    );
    await tester.tap(find.text(L10n.t('notice_close')));
    await tester.pumpAndSettle();
    expect(find.byType(TextButton), findsNothing);
    expect(adapter.dismissed, ['config:1']);
  });

  testWidgets('the agents that now reach the general memory are named', (tester) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final adapter = _Adapter([
      {
        'id': 'mcp_general_memory',
        'kind': 'mcp_general_memory',
        'names': ['Claude Code', 'Codex'],
      },
    ]);
    final client = MemoApiClient(baseUrl: 'http://memo.test');
    client.dio.httpClientAdapter = adapter;
    final container = ProviderContainer(overrides: [
      apiClientProvider.overrideWithValue(client),
      authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
    ]);
    container.listen(authGateProvider, (_, _) {});
    await tester.pumpWidget(UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        builder: (context, child) => MediaQuery(
          data: MediaQuery.of(context).copyWith(textScaler: const TextScaler.linear(1.3)),
          child: child!,
        ),
        home: const Scaffold(body: Stack(children: [DataNoticeCard()])),
      ),
    ));
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    final text = L10n.t('notice_mcp_general_memory', {'names': 'Claude Code, Codex'});
    expect(text, contains('Claude Code, Codex'));
    expect(find.text(text), findsOneWidget);
    expect(tester.getBottomLeft(find.text(L10n.t('notice_close'))).dy, lessThan(640));
    await tester.tap(find.text(L10n.t('notice_close')));
    await tester.pumpAndSettle();
    expect(find.text(text), findsNothing);
    expect(adapter.dismissed, ['mcp_general_memory']);

    await tester.pumpWidget(const SizedBox());
    container.dispose();
  });
}
