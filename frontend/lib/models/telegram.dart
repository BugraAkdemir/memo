class TelegramStatus {
  final bool configured;

  /// The person paused the bot: it neither listens nor writes until resumed.
  final bool paused;
  final bool connected;
  final bool reconnecting;
  final String lastError;

  /// Why the bot cannot be reached: offline, invalid_token, conflict or error.
  /// Empty when there is no error, or from an older backend.
  final String lastErrorCode;
  final String botUsername;
  final bool ownerLinked;
  final String ownerName;

  /// The backend is waiting for the pairing code it gave out.
  final bool pairingActive;

  const TelegramStatus({
    required this.configured,
    this.paused = false,
    required this.connected,
    required this.reconnecting,
    required this.lastError,
    this.lastErrorCode = '',
    required this.botUsername,
    required this.ownerLinked,
    required this.ownerName,
    this.pairingActive = false,
  });

  factory TelegramStatus.fromJson(Map<String, dynamic> json) => TelegramStatus(
        configured: json['configured'] as bool? ?? false,
        paused: json['paused'] == true,
        connected: json['connected'] as bool? ?? false,
        reconnecting: json['reconnecting'] as bool? ?? false,
        lastError: json['last_error'] as String? ?? '',
        lastErrorCode: json['last_error_code'] as String? ?? '',
        botUsername: json['bot_username'] as String? ?? '',
        ownerLinked: json['owner_linked'] as bool? ?? false,
        ownerName: json['owner_name'] as String? ?? '',
        pairingActive: json['pairing_active'] == true,
      );
}
