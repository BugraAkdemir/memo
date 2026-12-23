/// Which messages of other people an AI model may read. Mirrors Go
/// `webserver.MessageReading`.
class MessageReading {
  final bool whatsappPlans;
  final bool mailAi;
  final bool mailMemory;

  /// The model that would read them; empty for the one on this computer.
  final String whatsappReader;
  final String mailReader;

  /// Automatic replies or drafts are on for this channel: a model reads its
  /// messages for them, whatever the switches above say.
  final bool whatsappReplies;
  final bool mailReplies;

  /// The person has not been told yet that this is off now.
  final bool notice;

  const MessageReading({
    this.whatsappPlans = false,
    this.mailAi = false,
    this.mailMemory = false,
    this.whatsappReader = '',
    this.mailReader = '',
    this.whatsappReplies = false,
    this.mailReplies = false,
    this.notice = false,
  });

  factory MessageReading.fromJson(Map<String, dynamic> json) => MessageReading(
        whatsappPlans: json['whatsapp_plans'] == true,
        mailAi: json['mail_ai'] == true,
        mailMemory: json['mail_memory'] == true,
        whatsappReader: json['whatsapp_reader'] is String ? json['whatsapp_reader'] as String : '',
        mailReader: json['mail_reader'] is String ? json['mail_reader'] as String : '',
        whatsappReplies: json['whatsapp_replies'] == true,
        mailReplies: json['mail_replies'] == true,
        notice: json['notice'] == true,
      );
}
