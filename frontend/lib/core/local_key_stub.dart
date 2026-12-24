import 'package:web_socket_channel/web_socket_channel.dart';

String readLocalKey() => '';

WebSocketChannel connectWebSocket(Uri uri, Map<String, String> headers) =>
    WebSocketChannel.connect(uri);
