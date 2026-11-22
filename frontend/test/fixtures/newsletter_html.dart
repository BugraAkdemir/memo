// Representative marketing newsletter: nested layout tables, fixed 600px
// container, percentage cells, bgcolor cells, linked images, valign and
// vertical-align, inline/embedded CSS. Mirrors what Kariyer.net / LinkedIn
// style mails send; used to guard the mail renderer against layout crashes.
const newsletterHtml = '''
<!DOCTYPE html><html><head>
<style>
  body { margin:0; padding:0; background:#f2f2f2; }
  .btn { background:#ff6a00; color:#ffffff; padding:12px 24px; text-decoration:none; }
  @media only screen and (max-width:600px) { .col { width:100% !important; } }
</style></head>
<body style="margin:0">
<table width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f2f2f2">
 <tr><td align="center" valign="top">
  <table width="600" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;width:100%" bgcolor="#ffffff">
   <tr><td style="padding:16px" valign="middle">
     <table width="100%"><tr>
       <td width="50%" valign="middle"><a href="https://www.kariyer.net"><img src="https://img.example/logo.png" width="140" height="40" alt="Kariyer.net" style="display:block;vertical-align:baseline"></a></td>
       <td width="50%" align="right" style="font-size:12px;color:#888888">22 Kasım 2026</td>
     </tr></table>
   </td></tr>
   <tr><td><a href="https://www.kariyer.net/kampanya"><img src="https://img.example/hero.jpg" width="600" height="300" alt="Yeni yılda zam beklentini paylaş" style="display:block;width:100%;height:auto"></a></td></tr>
   <tr><td bgcolor="#1b1464" style="padding:24px;color:#ffffff;font-family:Arial">
     <h1 style="margin:0;font-size:24px">Yeni yıldaki zam beklentini paylaş! 👈</h1>
     <p style="line-height:1.5">Anketimize katıl, sektöründeki ortalama zam beklentisini gör.</p>
     <table cellpadding="0" cellspacing="0"><tr><td bgcolor="#ff6a00" style="border-radius:4px">
       <a class="btn" href="https://www.kariyer.net/anket">Ankete katıl</a></td></tr></table>
   </td></tr>
   <tr><td style="padding:16px">
     <table width="100%"><tr>
       <td class="col" width="33%" valign="top" style="padding:8px"><img src="https://img.example/a.png" width="160" height="100" alt="İlan 1"><p>Yazılım Mühendisi</p></td>
       <td class="col" width="33%" valign="top" style="padding:8px"><img src="https://img.example/b.png" width="160" height="100" alt="İlan 2"><p>Ürün Yöneticisi</p></td>
       <td class="col" width="34%" valign="top" style="padding:8px"><table><tr><td><span style="vertical-align:baseline">İç içe</span> <b>tablo</b></td></tr><tr><td colspan="2"><img src="https://img.example/c.png" alt="İlan 3"></td></tr></table></td>
     </tr></table>
   </td></tr>
   <tr><td align="center" style="padding:16px;font-size:11px;color:#999999">
     Bu e-postayı almak istemiyorsan <a href="https://www.kariyer.net/unsubscribe">abonelikten çık</a>.
     <img src="https://track.example/open.gif" width="1" height="1" alt="">
   </td></tr>
  </table>
 </td></tr>
</table>
</body></html>
''';
