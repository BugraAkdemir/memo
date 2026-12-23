import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/models/task_list.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/tasklist_provider.dart';

class _Api extends MemoApiClient {
  _Api(this.answer) : super(baseUrl: 'http://memo.test');
  final Object answer;
  int asked = 0;

  @override
  Stream<TaskChatEvent> taskEventStream({CancelToken? cancelToken}) {
    asked++;
    return Stream.error(answer);
  }
}

DioException _http(int status) {
  final request = RequestOptions(path: '/api/tasks/events');
  return DioException.badResponse(
    statusCode: status,
    requestOptions: request,
    response: Response(requestOptions: request, statusCode: status),
  );
}

void main() {
  // An account without the Agent permission may not see task lists. Every open
  // window asked again every three seconds, for as long as it was open.
  for (final (what, answer, again) in [
    ('refused', _http(403), false),
    ('refused, in a browser', Exception('HTTP 403: {"error":"forbidden"}'), false),
    ('Memo is starting', _http(503), true),
    ('Memo is not there, in a browser', Exception('Failed to fetch'), true),
  ]) {
    testWidgets('task events: $what', (tester) async {
      final api = _Api(answer);
      final container = ProviderContainer(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          authGateProvider.overrideWith(
            (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
          ),
        ],
      );
      container.listen(authGateProvider, (_, _) {});
      await tester.pump();
      container.listen(chatTasksProvider, (_, _) {});
      await tester.pump();
      expect(api.asked, 1);
      await tester.pump(const Duration(seconds: 4));
      expect(api.asked, again ? 2 : 1);

      // Somebody else signs in.
      container.read(chatTasksProvider.notifier).reconnectNow();
      await tester.pump();
      expect(api.asked, again ? 3 : 2);
      container.dispose();
      await tester.pump();
    });
  }
}
