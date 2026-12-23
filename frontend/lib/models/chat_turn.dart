import 'agent.dart';

/// What a chat is doing right now (GET /api/chats/turn).
class ChatTurnState {
  final bool running;

  /// The permission question the running turn is waiting on, if any.
  final AgentEvent? permission;

  const ChatTurnState({required this.running, this.permission});

  factory ChatTurnState.fromJson(Map<String, dynamic> json) {
    final permission = json['permission'];
    return ChatTurnState(
      running: json['running'] == true,
      permission: permission is Map<String, dynamic>
          ? AgentEvent.fromJson(permission)
          : null,
    );
  }
}

/// The server ended the turn with an error of its own: it is over and saved in
/// the chat. Every other error on a chat stream means that the connection broke.
class TurnFailedException implements Exception {
  final String message;
  const TurnFailedException(this.message);

  /// Somebody pressed stop, on this device or on another one.
  bool get wasStopped => message.startsWith('⏹️');

  @override
  String toString() => 'Exception: $message';
}
