/// Which messages of other people an AI model may read. Mirrors Go
/// `webserver.MessageReading`.
class MessageReading {
  final bool whatsappPlans;
  final bool mailAi;
  final bool mailMemory;

  /// The model that would read them; empty for the one on this computer.
  final String whatsappReader;
  final String mailReader;

  /// The person has not been told yet that this is off now.
  final bool notice;

  const MessageReading({
    this.whatsappPlans = false,
    this.mailAi = false,
    this.mailMemory = false,
    this.whatsappReader = '',
    this.mailReader = '',
    this.notice = false,
  });

  factory MessageReading.fromJson(Map<String, dynamic> json) => MessageReading(
        whatsappPlans: json['whatsapp_plans'] == true,
        mailAi: json['mail_ai'] == true,
        mailMemory: json['mail_memory'] == true,
        whatsappReader: json['whatsapp_reader'] is String ? json['whatsapp_reader'] as String : '',
        mailReader: json['mail_reader'] is String ? json['mail_reader'] as String : '',
        notice: json['notice'] == true,
      );
}
