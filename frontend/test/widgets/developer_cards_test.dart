import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/dev_gateway.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/developer/claude_code_connect_row.dart';
import 'package:memo_flutter/widgets/developer/gateway_key_settings.dart';

/// A backend that records what the switch sends.
class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:8090');
  ClaudeCodeCLIState state = const ClaudeCodeCLIState();
  final List<(bool, String)> sent = [];

  @override
  Future<ClaudeCodeCLIState> getClaudeCodeCLIState() async => state;

  @override
  Future<ClaudeCodeCLIState> setClaudeCodeCLIConnected({
    required bool connect,
    required String baseUrl,
    String model = '',
  }) async {
    sent.add((connect, model));
    return state = ClaudeCodeCLIState(connected: connect, model: connect ? model : '');
  }
}

Widget _app(Widget child, [MemoApiClient? api]) => ProviderScope(
      overrides: [
        if (api != null) apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
        gatewayModelsProvider.overrideWith((ref) async => const [
              GatewayModel(id: 'openai/gpt-4o', type: 'openai'),
              GatewayModel(id: 'local/qwen', type: 'local'),
            ]),
      ],
      child: MaterialApp(home: Scaffold(body: SingleChildScrollView(child: child))),
    );

void main() {
  SwitchListTile connectSwitch(WidgetTester tester) =>
      tester.widget<SwitchListTile>(find.byType(SwitchListTile));

  testWidgets('Claude Code is connected with a model, never before one is picked', (tester) async {
    final api = _Api();
    await tester.pumpWidget(_app(const ClaudeCodeConnectRow(baseUrl: 'http://127.0.0.1:8090'), api));
    await tester.pumpAndSettle();
    expect(connectSwitch(tester).onChanged, isNull,
        reason: 'without a model every claude command would fail');

    await tester.tap(find.byType(DropdownButtonFormField<String>));
    await tester.pumpAndSettle();
    await tester.tap(find.text('local/qwen').last);
    await tester.pumpAndSettle();
    expect(api.sent, isEmpty, reason: 'picking a model alone changes nothing');

    await tester.tap(find.byType(SwitchListTile));
    await tester.pumpAndSettle();
    expect(api.sent, [(true, 'local/qwen')]);
    expect(connectSwitch(tester).value, isTrue);

    await tester.tap(find.byType(SwitchListTile));
    await tester.pumpAndSettle();
    expect(api.sent.last.$1, isFalse);
    expect(connectSwitch(tester).value, isFalse);
    expect(connectSwitch(tester).onChanged, isNotNull,
        reason: 'the last model stays picked, so it can go on again');
  });

  testWidgets('the key is shown although this computer does not need it', (tester) async {
    await tester.pumpWidget(_app(GatewayKeySettings(
      config: const DevGatewayConfig(token: 'memo-secret-key'),
      onRequireChanged: (_) {},
      onRegenerate: () {},
    )));
    expect(find.text('memo-secret-key'), findsOneWidget);
    expect(find.text(L10n.t('dev_gateway_rotate_token_button')), findsOneWidget);
  });

  testWidgets('a masked key is not offered for copying', (tester) async {
    await tester.pumpWidget(_app(GatewayKeySettings(
      config: const DevGatewayConfig(token: '••••3456'),
      onRequireChanged: (_) {},
      onRegenerate: () {},
    )));
    expect(find.text('••••3456'), findsNothing);
    expect(find.text(L10n.t('dev_gateway_token_admin_only')), findsOneWidget);
    expect(find.text(L10n.t('dev_gateway_rotate_token_button')), findsNothing);
  });
}
