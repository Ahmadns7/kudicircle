# KudiCircle

[English](README.md) | **Hausa**

**Yana aiki a: https://kudicircle.qd.je** (madadin: https://kudicircle.duckdns.org)

Tsarin dandalin sada zumunta na zamani da Ahmad Nasir Sadiq na
MercuReal Tech Solutions ya gina daga farko. Lambar kwamfuta da UI na asali —
Go API + React frontend, adana bayanai a SQLite, turawa da binary guda ɗaya.

## Abubuwan da aka aiwatar

- Asusu: rajista (suna, sunan mai amfani da aka zaɓa tare da duba ko yana
  samuwa, imel, kalmar sirri + tabbatarwa, ma'aunin ƙarfi, nunawa/ɓoyewa) da
  shiga da imel KO sunan mai amfani (ba ya kula da manyan/ƙananan haruffa ko
  sarari), cookies na tuna ni (kwana 30) da na zaman burauza, kalmomin sirri
  na bcrypt, alamun zama da aka yi hashing, jerin zama/soke su + fita daga
  ko'ina, takaita shiga (CAPTCHA bayan gazawa 3, kullewa na minti 15 bayan
  10), kurakurai na gama-gari da ba sa bayyana ko asusu yana nan
- Kariya daga bots: CAPTCHA na lissafi da aka ɗauki nauyi a gida (SVG da
  uwar garken ta ƙirƙira, amsoshi masu amfani sau ɗaya da aka yi hashing,
  ƙarewa minti 5, sabuntawa) a rajista, mantuwar kalmar sirri da bayan
  shiga da ya gaza, tare da filin honeypot da mafi ƙarancin lokacin cike fom
- Sake saita kalmar sirri + tabbatar da imel: alamomi masu ƙarewa da amfani
  sau ɗaya da aka adana da hashing, ana aikawa ta imel a SMTP idan an saita
  (hanyoyin haɗi suna komawa log ɗin uwar garke ta `sendAuthEmail` a
  `internal/app/auth.go` idan ba a saita ba), tare da sake saitawa masu
  jiran aiki da aka jera wa admins a `GET /api/admin/password-resets`.
  Tabbatarwa ba ta toshewa. Sabbin shigogi kuma suna jawo imel na faɗakarwar
  tsaro. Saita `PUBLIC_BASE_URL` don hanyoyin haɗi masu kyau a bayan proxy,
  da `TRUST_PROXY=true` don amincewa da `X-Forwarded-For`/`CF-Connecting-IP`
  don takaita ƙima (tutar `Secure` ta cookie ta riga tana mutunta
  `X-Forwarded-Proto`, misali a bayan ramin Cloudflare)
- Bayanan martaba: suna, bio, wuri, matsayi/yanayi, ɗora avatar, kasancewa
  a layi (mai aiki a cikin minti 5), shafukan bayanan martaba tare da
  sharhin bango (guestbook), README na bayanan martaba irin na GitHub
  (markdown mai aminci, Rubutu/Duba, samfura), da lambobin yabo — Founder/
  Admin suna ficewa ga ma'aikata, lambobin yabo masu samuwa ga admins da
  masu amfani (ciki har da Top Fan da Top Interaction), har zuwa 10 da ake
  nunawa a bayanan martaba tare da chips masu raguwa da kansu
- Feed: posts, posts na hoto (jpg/png/gif/webp, max 5MB), martani
  (like/love/haha/wow/sad/angry), sharhi masu zaren tare da amsoshi,
  rabawa/sake post tare da sharhi, posts da aka adana/aka yi wa alama,
  gyaran post, mai zaɓar masu sauraro (na jama'a/abokai/ni kaɗai, ana
  aiwatarwa a uwar garke), zaɓe tare da jefa ƙuri'a da sakamakon kashi,
  binciken sabbin posts na sakan 30
- Stories: stories na hoto/rubutu na awanni 24 tare da tray, bin diddigin
  kallo, ƙididdigar kallon marubuci, goge naka
- Sunayen masu amfani: @handle na musamman daga farkon imel, mai gyarawa,
  ambaton @ a posts/sharhi/stories yana sanar da mai amfani da aka ambata
- Biyayya: bi/daina bi daban da abokai, ƙididdigar mabiya/masu bi
- Events: ƙirƙira, jerin masu zuwa, RSVPs na zuwa/mai sha'awa tare da
  ƙididdiga
- Kasuwa: jerin naira tare da hoto/rukuni, duba/bincika/tace, yi alamar an
  sayar, aika saƙo ga mai sayarwa
- Tunawa: katin ranar yau a shekarun baya (wata/rana ɗaya a shekarun da suka
  wuce, madadin ajiya ga posts da suka wuce kwana 30)
- Notes: posts masu tsayi tare da take
- Groups: ƙirƙira, jeri, shiga/fita, post a group kaɗai da shafukan group,
  dokokin group, amincewar shiga, da haƙƙin admin/moderator na group da aka
  iyakance da ana aiwatarwa a uwar garke (babu damar shiga shafin ko walat)
- Abokai: buƙatu, karɓa, matsayin aboki a bayanan martaba
- Saƙonnin sirri tsakanin abokai, tare da masu zaɓar mutane na bincika yayin
  rubutu (waɗanda ba abokai ba suna samun zaɓin Ƙara Aboki maimakon haka):
  martani, pins, alamun rubutu/karatu, tare da **DM media** — hotuna
  (5MB), bidiyo (25MB, ≤minti 2), saƙonnin murya (≤minti 5) da takardu
  (PDF/TXT/MD/CSV/DOCX/XLSX/PPTX/ZIP, 10MB) ta takardar haɗewa,
  ja-da-saki ko liƙawa, tare da tray na duba, ci gaban ɗorawa da sake
  gwadawa. Abubuwan da aka haɗa na sirri ne ta gini: ana adana su a
  `private_uploads/dm/` (0600, sunaye bazuwar) kuma ana ba da su ga mai
  aikawa/mai karɓa na saƙo mai rai kaɗai (404 iri ɗaya ga kowa); ana gano
  nau'i daga magic bytes a kan jerin izini (ana ƙin executables, scripts,
  HTML/SVG da kari biyu), ana sake rubuta hotuna tare da cire EXIF/GPS
  (ana cire gutsuren metadata na GIF/WebP), ana bincika takardun da suka
  dogara da ZIP a matakin entry (babu macros/executables/traversal, iyakokin
  zip-bomb) kuma koyaushe ana saukar da su a matsayin
  `application/octet-stream`. Babu injin antivirus da ke aiki a ƙaramar VM —
  wannan jerin izini ne + binciken tsari, ba AV ba. Goge saƙo yana share
  fayilolinsa
- Sanarwa: buƙatun aboki/karɓa, likes, martani, sharhi da amsoshi, rabawa,
  biyayya, ambato, RSVPs na events, saƙonni, pokes, sharhin bango, shigar
  group — tare da ƙididdigar waɗanda ba a karanta ba
- Pokes
- Bincike a cikin mutane da posts
- Shoutbox: saƙonnin sidebar na jama'a
- Admin: babban panel na admin (More → Master panel) tare da matsayin
  master/admin/moderator, tabbatarwar mataki a ayyuka masu haɗari,
  ba da/soke lambobin yabo, dashboard na escrow (bincika da ID mai bin
  diddigi, jadawalin lokaci na daki-daki, saki/maido/daskare), da log ɗin
  bincike na ƙarawa kaɗai tare da katunan daki-daki da ake taɓawa don
  buɗewa. Sabbin rajista suna bin asusun wanda ya kafa ta tsohuwa.
- Shafin sauka ga baƙi da ba su shiga ba, PWA mai sakawa (manifest,
  service worker, shafin offline), da SEO meta / `robots.txt` /
  `sitemap.xml` (duba "SEO" a ƙasa)
- Shigar da abun ciki na demo (`SEED_DEMO=true` ko `-seed`; duba "Shigar
  demo" a ƙasa) tare da tsohon admin na demo guda ɗaya (`DEMO_MODE=true`)

## Aikin freelance, walat & escrow (biya na gaske ta Paystack)

**Biya na gaske ne ta Paystack. Bayanan kati a Paystack checkout kaɗai;
bayanan bankin fitar kuɗi a Wallet → Cash out kaɗai.** Adadin kobo ne cikakku a cikin
littafin lissafi na double-entry, na ƙarawa kaɗai (entries suna jimillar
sifili; gyare-gyare juyawa ne). Kowane aikin kuɗi mu'amala ɗaya ce ta
`BEGIN IMMEDIATE` tare da canje-canjen matsayi masu sharadi da maɓallin
idempotency da ake buƙata; hanyoyin kuɗi suna duba Origin kuma ana takaita
ƙimarsu. Kuɗi yana motsawa tsakanin masu amfani ta kwangiloli kaɗai — babu
canja wuri kai tsaye.

- Walat: ma'aunin da ke samuwa, escrow da aka riƙe/da ake samu, fitar kuɗi
  masu jiran aiki, tarihin da aka raba shafuka. Ƙara kuɗi ta Paystack
  daga ₦100, babu iyakar ajiya ko fitar kuɗi ta rana (kuɗin ajiya 1%). Fitar kuɗi daga ₦500 (kuɗi ₦100
  tsayayye, amincewar admin, sokewa yayin jiran aiki, ƙi tare da dalili yana
  maido cikakke)
- Bayanan martaba na freelancer: take, game da, har zuwa ƙwarewa 10,
  samuwa, har zuwa abubuwan portfolio 12; directory tare da binciken
  kalma/ƙwarewa, an haɗa daga bayanan martaba na yau da kullun, tare da
  sashe na **Freelancers da aka ba da shawara** (waɗanda aka nuna da farko,
  sannan kwangilolin da aka kammala, ƙima, ayyukan kwanan nan)
- Services: ₦500–₦1,000,000, isarwa kwana 1–90, har zuwa hotuna 3,
  mai aiki/da aka dakatar. Ɗaukar aiki yana ba da kuɗi ga escrow; freelancer
  yana karɓa ko ƙi (maido cikakke); abokin ciniki na iya sokewa kafin
  karɓa
- Jobs: kasafin kuɗi, ƙwarewa, wa'adin ƙarshe na zaɓi; shawara ɗaya ga
  kowane freelancer (mai gyarawa/mai janyewa yayin jiran aiki, yana bayyane
  ga abokin ciniki, wancan freelancer, admins kaɗai). Ɗaukar aiki yana cika
  job ɗin kuma yana sanar da sauran masu nema; bayan maido abokin ciniki na
  iya sake buɗewa
- Kwangiloli & escrow: jiran karɓa → yana ci gaba → an isar →
  an kammala/an soke/ana jayayya/an warware. Fayilolin isarwa na sirri (ana
  duba damar shiga a kowane saukarwa), madaukin neman canje-canje, babu
  saki da kansa (freelancer na iya neman admin ya yanke shawara kwana 3
  bayan isarwa), jayayya tana daskare escrow tare da bayanan rubutu, admin
  saki/maido/rabawa tare da dalilin rubutu (admins ba za su iya warware
  kwangilolinsu ba). Kwamishan 5% daga rabon freelancer a lokacin saki,
  ƙimar da aka ɗauki hoto a lokacin ba da kuɗi
- Ƙima: taurari 1–5 + bita bayan kwangila da aka kammala/warware, ɗaya ga
  kowane ɓangare ga kowace kwangila, matsakaici/ƙididdiga a bayanan martaba
  na freelancer da services
- Jerin da aka nuna: nuna service ko job da ke buɗe na ₦1,000 / kwana 7
  (ana nunawa da farko tare da lakabi; sake saya yana tsawaita; ana duba
  ƙarewa a tambayoyi)
- Walat na dandali & admin: ma'auni, jimillar kuɗi ta nau'i tare da tace
  kwanan wata, tarihi, layukan fitar kuɗi da jayayya, kuɗi masu gyarawa da
  admin (0–30%, ₦0–₦10,000 tsayayye) tare da log ɗin canji, da binciken
  littafi na "Check books". Masu amfani da aka haramta ba za su iya motsa
  kuɗi ba; admins har yanzu na iya daidaita kwangilolinsu da fitar kuɗinsu

### Haɓakar kasuwa (abubuwan manyan dandamali)

An yi wahayi daga Upwork, Fiverr, Freelancer.com, Toptal, PeoplePerHour,
Guru, Contra, 99designs, FlexJobs, da Truelancer — aiwatarwa na asali:

- **Milestones**: abokin ciniki yana raba escrow zuwa milestones; freelancer
  yana miƙawa, abokin ciniki yana amincewa don saki wani ɓangare (kwamishan
  ga kowane milestone)
- **Kunshin services**: har zuwa matakai 3 (Basic/Standard/Premium) tare da
  kwanakin isarwa + ƙididdigar bita, ƙarawa/ƙarin da aka biya, da FAQ ga
  kowane service; ɗaukar kunshi + ƙarawa yana ba da jimillar da aka haɗa
  kuɗi ga escrow
- **Kwangilolin awa + diary na aiki**: tayin awa na musamman tare da ƙima da
  iyakar mako; freelancer yana yin log ɗin lokaci tare da memo, abokin
  ciniki yana amince da entries don biya daga iyakar escrow, ƙarewa yana
  maido escrow da ba a yi amfani da shi ba
- **Gasanni**: kyauta da aka ba da kuɗi ga escrow a gaba, entries (yanayin
  makafi na zaɓi), wanda ya yi nasara ana biya shi ban da kwamishan, sokewa
  yana maido kyautar
- **Gayyata, shortlists, sake ɗauka**: gayyaci freelancers zuwa job, zaɓi/
  jera bayanan martaba a shortlist, tayin sake ɗauka da dannawa ɗaya bayan
  kwangila da aka kammala
- **Bincike da aka adana, faɗakarwar job, jobs da suka dace**: faɗakarwa
  tana sanar da freelancers lokacin da job mai dacewa ya fito; jobs da aka
  ba da shawara an jera su ta haɗuwar ƙwarewa
- **Gwajin ƙwarewa, lambobin yabo, tabbatar da asali**: ƙananan tambayoyi
  na asali (80%+ yana samun lambobin yabo na gwaji); admins suna ba da
  lambobin yabo na tabbatar da asali
- **Matakan mai sayarwa & maki na nasara**: New/Rising/Level 1/Level 2/Top
  Rated daga kammalawa, ƙima, da maki na nasara, tare da ƙididdigar lokacin
  amsawa
- **Nazarin samun kuɗi**: jadawalin shiga/fita na wata 12, juyawar shawara,
  ƙididdigar kwangila, abokan ciniki masu maimaitawa
- **Tayin musamman**: tayin ɗauka kai tsaye da ƙididdigar freelancer
  (tsayayye ko awa); karɓa yana ba da kuɗi ga escrow kuma yana fara
  kwangila

### Dashboard na admin, sanarwar push & referrals

- **Dashboard na admin** (admins kaɗai, `GET /api/admin/analytics`):
  jimilla (masu amfani, freelancers, services, jobs, jayayya da ke buɗe,
  fitar kuɗi masu jiran aiki, ma'aunin dandali/escrow/da aka biya, GMV +
  GMV da aka kammala, referrals, biyan kuɗin push), kwangiloli ta
  yanayi, samun dandali ta nau'in kuɗi, jadawalin rajista/kwangila na kwana
  30, rajista na kwanan nan, da ƙididdigar layi (jayayya, fitar kuɗi, sake
  saita kalmar sirri). Ayyukan fitar kuɗi/jayayya suna kasancewa a sashe na
  admin na Walat.
- **Sanarwar push**: Web Push na ma'auni (RFC 8291 ɓoye bayanan
  `aes128gcm` + RFC 8292 VAPID), an aiwatar da ɗakin karatu na ma'auni na
  Go — babu asusun sabis na push ko dogaro na waje fiye da sabis na push na
  burauza da kansa. Maɓallan VAPID suna fitowa daga `VAPID_PUBLIC_KEY` /
  `VAPID_PRIVATE_KEY` (maɓallan raw na base64url) idan an saita, in ba
  haka ana ƙirƙira su sau ɗaya kuma ana adana su a bayanan bayanai
  (`app_settings`); `VAPID_SUBJECT` yana zuwa `mailto:` na tuntuɓa ta
  tsohuwa. Masu amfani suna kunna/kashewa ga kowane na'ura daga bayanan
  martabarsu ko walat; kowace sanarwa a cikin app kuma ana jera ta don push.
  Ana takaita ƙarshen biyan kuɗi zuwa rundunonin push na burauza da aka sani
  (kariyar SSRF); `PUSH_ALLOW_LOCAL_ENDPOINTS=true` kuma yana ba da izinin
  ƙarshen localhost don gwajin gida kaɗai — kada a taɓa kunna shi a
  samarwa. Push yana buƙatar HTTPS (ko localhost) kuma, a iOS, PWA da aka
  shigar.
- **Referrals**: kowane mai amfani yana da lambar/hanyar referral
  (`/?ref=CODE`, ana nunawa a bayanan martaba da walat tare da kwafi/rabawa
  da ƙididdiga). Rajista ta hanyar haɗi yana yin rikodin referral; lokacin
  da wanda aka gayyata ya kammala kwangilarsa **ta farko**, mai gayyata da
  wanda aka gayyata kowannensu yana karɓar bonus na Kudi Credit na ₦500
  ta littafin lissafi (`referral_bonus` Kudi Credit, ana kashe shi a
  cikin KudiCircle kaɗai). Biya idempotent ne (canjin matsayi mai sharadi a cikin
  mu'amalar kammala kwangila), an iyakance zuwa referrals 50 da aka ba da
  lada ga kowane mai gayyata, kuma lambobin kai/mara inganci ana yin watsi
  da su ba tare da toshe rajista ba.

## Haɓakar abubuwa 100 (Disamba 2026)

Binciken abokan hamayya (Upwork/Fiverr/Freelancer/PeoplePerHour/Contra/
Toptal/Facebook/LinkedIn/X/Terawork/Jobberman/OPay/PalmPay/Chipper) da
cikakken jerin duba suna rayuwa a `docs/feature-research-100.md`. An
aiwatar, an haɗa: tsaron asusu (TOTP 2FA + lambobin dawo da ake aiwatarwa a
shiga, abubuwan tsaro, canjin kalmar sirri/imel na mataki, kashewa, fitar
da bayanai, sirri, toshe/kashe sauti, rahoto + layin daidaitawa, daskare
tsoro, maki na dubawa); bayanan martaba/gano (cikakke, samuwa, harsuna/
yankin lokaci, ƙididdigar amsawa/maimaitawa, yabo, shawarwari, pins,
ra'ayoyi/PYMK, ƙwarewa/rukuni masu tasowa, bincike mai fuskoki, tarin,
katin rabawa); jobs/kwangiloli/saƙonni (tambayoyin tantancewa, samfura,
kwatanta, gyara/janyewa, rufe/kwafi, jadawalin lokaci, bita, tukwici ta
littafin lissafi, notes, sigar isarwa, martanin saƙo/gyara/rubutu/alama/
pins/bincike, amsoshi masu sauri, hirarraki); zamantakewa/walat (hashtags,
alamun shafi, posts da aka pin/quote/drafts/da aka tsara, dokokin group/
matsayi, tunatarwar events, martanin sharhi/gyara, binciken walat/CSV/
bayani, mai bayyana escrow, mai lissafin kuɗi, manufofin ajiya + buƙatun
biya + invoices, maki na amana, mai gano zamba);
dandali/zane (abubuwan sanarwa/awannin shiru/haɗawa/taƙaitawa, masu amfani
na admin/bincike/sanarwa/kulawa/tutoci, ra'ayi, taimako/dokoki/gaskiya,
jigon haske/duhu/tsarin, girman rubutu, rage motsi, mai ajiye bayanai,
gajerun hanyoyin madannai, drafts na offline). Hubs suna ƙarƙashin Discover
/ Work / Social / Security / Settings a cikin app.

## Amincewa & tabbatarwa (Disamba 2026)

- Kowane mu'amalar walat tana ɗauke da tunatarwa na musamman, mai bin
  diddigi na `KC-TXN-…`; taɓa mu'amala yana buɗe katin daki-daki tare da
  lambar QR, zaɓuɓɓukan Rabawa da Buga rasit
- Tabbatarwa na jama'a a https://kudicircle.qd.je/verify — babu asusu da
  ake buƙata, liƙa tunatarwa na `KC-TXN-…` ko hanyar tabbatarwa ta invoice
  don tabbatar da gaskiyarta; babu bayanan sirri da ake nunawa
- Invoices suna ɗauke da lambar QR da ke haɗawa zuwa shafin tabbatarwarsu
- UI na waya da farko: menus na aiki na ƙasan takarda da cikakken binciken
  amsawa (babu ambaliyar a kwance, maƙasudin taɓawa 44px, tebur suna zama
  katuna a wayoyi)

Abubuwan kuɗi na gaske ne ta Paystack — duba a sama.

## Ƙarin kwanan nan (Disamba 2026)

- Shiga na zamantakewa: Google da GitHub suna aiki (Facebook/X ana tallafa
  su a lamba, ana kunna su lokacin da aka saita maɓallan OAuth ɗinsu),
  tare da haɗin asusu mai aminci da matakin saita kalmar sirri a shigarwa
  don rajistar zamantakewa
- Passkeys (WebAuthn): shiga da yatsa/fuska/PIN na na'ura da tabbatarwar
  mataki; biometrics ba sa barin na'urar mai amfani. TOTP 2FA yana aiki
  tare da apps na tabbatarwa na ma'auni (saitin QR)
- Telegram: @KudiCircleBot (tabbatar da mu'amaloli, duba jobs/services,
  kuɗi, mataimakin Ask Kudi cikin Turanci/Hausa, haɗin asusu da sanarwa,
  umarnin group, binciken inline, aikin ƙasa na Mini App) da tashar
  @KudiCircleJobs, inda ake post sabbin jobs da ke buɗe; bin tashar mataki
  ne na shigarwa na zaɓi da ke samun Kudi Points
- Ask Kudi: mataimakin AI a cikin shafi tare da tushen ilimin KudiCircle da
  aka zaɓa (Turanci/Hausa), amsoshi masu tushe, babu damar shiga bayanan
  asusun sirri
- Fun hub: jerin shiga na yau da kullun, tambaya, ƙafafun bonus, ƙalubalen
  mako da leaderboard ta amfani da Kudi Points da ba a iya fitarwa

## Menu na More da aka rarraba + Toolbox (Disamba 2026)

An tsara More zuwa rukuni masu wayo — Profile & account (bayanan martaba,
README, lambobin yabo, an tabbatar, tsaro, saituna, babban panel ga
ma'aikata), Work, Money, Social, Discover, Fun da Admin (ma'aikata kaɗai)
— tare da binciken menu, gajerun hanyoyin da aka pin, na kwanan nan da
sashe masu naɗewa. Ƙarin abubuwa masu amfani 100 an rubuta kuma an ba su
fifiko a `docs/features-100-more.md`; 68 sun fito a wancan gudu, ciki har
da Toolbox (masu gina bio/shawara/invoice, masu lissafin ƙima/escrow/
ajiya/kasafin kuɗi — masu lissafi kaɗai, masu gina caption/
shoutout, notes na sirri, jerin ayyuka da jerin karatu da `/api/extras/*`
ke tallafawa, kayan aikin rubutu/yankin lokaci/naúra, kalmar Hausa da
karin magana na rana, masu ƙidayar pomodoro/numfashi, da samfuran
sanarwa/daidaitawa na ma'aikata). Notes/ayyuka/hanyoyin haɗi na sirri ne
ga kowane mai amfani, ana duba mallaka a kowane buƙata, kuma uwar garke ba
ta taɓa ɗauko hanyoyin haɗi da aka adana.


## Ayyukan sa ido, tsaro & girma (25 Disamba 2026)

Yana aiki a production; hukuncin kudi koyaushe na admin ne.

- **Ops wake queue:** server yana rubuta `ops_events` (neman
  cash-out, dispute, payout ya gaza = severity 3 + Telegram DM zuwa
  admin; escrow an cika, webhook na deposit ya gaza, rahoton mai
  amfani = severity 2; sabbin masu amfani 25/50/75/100 = digest).
  `GET /api/ops/ping-status` yana nuna adadi kawai, babu bayanan
  mai amfani.
- **Money reconciliation:** kowane awa ana duba ledger, kullum ana
  daukar Paystack balance (karatu kawai). Idan akwai bambanci da ba
  a bayyana ba, ana tada severity 3. Ba ya taba canza balance.
- **Stuck-money watchdog:** kowane awa ana neman cash-out da ya
  wuce awa 12, dispute da ya yi shiru awa 48, escrow da babu
  delivery kwana 7. Fadakarwa kawai; sakonnin da aka tsara
  (Turanci/Hausa) ba a aika su kai tsaye.
- **Backups:** kullum ana backup na SQLite cikin aminci, gzip +
  SHA-256, kwafi mai rufaffen age a wajen VM, da restore drill
  kowane mako (Lahadi 04:00 WAT). Plaintext backup ba ya barin VM.
- **Fraud flags:** ana yi wa asusun banki iri daya, deposit zuwa
  cash-out da sauri, da matsalar referral alama kawai domin admin
  ya duba. Babu automatic ban ko daskare kudi. Ba a tattara lambar
  waya, don haka babu phone badge.
- **Digest & KPI:** digest kullum 08:00 WAT, KPI kowane Litinin
  08:30 WAT (`deploy/ops-digest.py`, karatu kawai). "Real" users
  ba su hada test/demo ba; adadin tracker zuwa 100 ya hada demo,
  ana rubuta shi daban.
- **Synthetic health check:** kowane awa ana duba health, login,
  jobs/landing/fees, ping-status, kwanakin SSL, disk da RAM;
  email idan yanayi ya canza kawai. Ba ya restart komai.
- **Deploy safety:** `deploy/deploy.sh` + `deploy/smoke.sh` —
  backup kafin deploy, ajiye tsohon binary/dist, smoke test, da
  rollback daya idan ya gaza. Ba a maido database a rollback.
- **Job-match alerts:** sabon aiki yana dacewa da freelancers da
  suka yarda da skill dinsu nan take; ba a aika sanarwa sau biyu.
  Telegram ga wadanda suka hada account kuma suka kunna
  notifications kawai.
- **Activation segments:** adadin rukuni ga admin kawai da
  tsarin sako na Turanci/Hausa. Ba a aika komai ga masu amfani
  ba tare da izinin operator ba.
- **Trust signals:** badge na `bank_verified` da `first_escrow`
  ana lissafa su a lokacin karatu; bank details ba sa fitowa.
- **Telegram admin commands:** `/ops`, `/pending`, `/users` ga
  admin a private chat kawai; adadi kawai, karatu kawai, babu
  umarnin kudi. Server yana saka su a bot menu na admin chat
  kawai (menu na jama'a ba ya canzawa).
- **Tsaron admin money:** release/refund na Paystack na bukatar
  admin, origin check, rate limit, step-up auth da dalili a
  rubuce; ana ajiye pending state kafin kiran waje, kuma ana
  gyara desync cikin aminci. Admin ba zai yi aiki a contract
  dinsa ba. Bukatar API mai canzawa da cookie ba tare da
  Origin/Referer na wannan site ba ana kin ta. Fayilolin
  sirri ana sake duba mallaka a kowane request.

### Shawarar architecture (KC-03/05/06)

- **Single instance da gangan:** Go process daya + SQLite (WAL)
  a karamin VM daya ya isa a yanzu. Rate limiter da scheduler na
  cikin memory suna daukar instance daya ne.
- **Iyakar SQLite an yarda da ita:** mai rubutu daya a lokaci
  daya, babu horizontal scaling. Postgres + Redis sai kafin
  multi-instance deployment.
- **Password:** bcrypt DefaultCost (10), kimanin 73 ms a gwaji.
  Argon2id da rehash-on-login shi ne shirin gaba; babu canji mai
  rushewa yanzu.

## Gudu

```bash
cd web && npm install && npm run build && cd ..
go build -o circle-server ./cmd/server
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
```

### Masu canjin yanayi

| Mai canji | Tsohuwa | Manufa |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8080` | Adireshin sauraro. Ka riƙe shi a localhost a bayan reverse proxy / rami; ka ɗaure shi da faɗi da gangan kaɗai. |
| `DATA_DIR` | `./data` | Bayanan bayanai na SQLite (`circle.db`, yanayin WAL) tare da `uploads/` (hotunan jama'a) da `private_uploads/` (fayilolin isarwa na kwangila). Ka yi wa wannan directory backup — duba "Backups & sa ido". |
| `WEB_DIR` | `./web/dist` | Frontend da aka gina don bayarwa. |
| `SECURE_COOKIES` | _(ba a saita ba)_ | Saita `true` a bayan HTTPS don cookies na zama su sami tutar `Secure`. |
| `PUBLIC_BASE_URL` | _(ba a saita ba)_ | Asalin jama'a, misali `https://your-domain.example` (babu hanyar baya). Ana amfani da shi don gina hanyoyin haɗi na sake saita kalmar sirri / tabbatar da imel; saita shi duk lokacin da ake isa shafin ta proxy ko rami don hanyoyin haɗi su nuna ainihin domain. |
| `TRUST_PROXY` | _(ba a saita ba)_ | Saita `true` **kaɗai** lokacin da proxy/rami amintacce a gaban uwar garke ya saita `X-Forwarded-For` / `CF-Connecting-IP`, don takaita ƙima ya yi amfani da ainihin IP na abokin ciniki. Ka bar shi ba a saita ba idan abokan ciniki na iya isa uwar garke kai tsaye — in ba haka ba za su iya yin kwaikwayon waɗannan headers. |
| `SEED_DEMO` | _(ba a saita ba)_ | Saita `true` don shigar da masu amfani/abun ciki na demo a farawa (duba "Shigar demo"). Daidai da tutar `-seed`. Kashe shi kuma bayan shigarwa. |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` | _(an ƙirƙira + an adana a DB)_ | Maɓallan Web Push VAPID na zaɓi (base64url raw: ma'anar jama'a mai byte 65, scalar na sirri mai byte 32). Saita duka biyu don pin maɓallai a sake saita bayanan bayanai; ƙima mara inganci tana gaza farawa. |
| `VAPID_SUBJECT` | `mailto:sadiqahmadnasir7@gmail.com` | Da'awar VAPID `sub` (`mailto:` ko URL na tuntuɓa na `https:`). |
| `PUSH_ALLOW_LOCAL_ENDPOINTS` | _(ba a saita ba)_ | Gwajin gida kaɗai: ba da izinin ƙarshen push na `http://localhost`. Kada a taɓa kunna shi a samarwa. |
| `OAUTH_GOOGLE_CLIENT_ID` / `_SECRET`, `OAUTH_GITHUB_*`, `OAUTH_FACEBOOK_*`, `OAUTH_X_*` | _(ba a saita ba)_ | Shiga na zamantakewa (Google/GitHub/Facebook/X). Maɓallin mai bayarwa yana bayyana lokacin da aka saita ID da sirrinsa duka biyu kaɗai. Duba `docs/social-login-setup.md`. |
| `DEMO_MODE` | _(ba a saita ba)_ | Tsohon demo na asusu guda ɗaya: a bayanan bayanai **mara komai**, yana shigar da admin na demo (`demo@mercureal.chat` / `demo-password`). Kada a taɓa kunna shi a misali na jama'a ba tare da canza waccan kalmar sirri ba. |

Mataimakan turawa (backups na yau da kullun, healthcheck, maido) suna
rayuwa a `deploy/` — duba "Backups & sa ido" a ƙasa.

## Shafin sauka & PWA

Baƙi da ba su shiga ba suna samun shafin sauka na jama'a da ke bayyana
KudiCircle (zamantakewa + aikin freelance + walat/escrow ta Paystack)
tare da kiran aiki na rajista / shiga; masu amfani da suka shiga suna zuwa
cikin app kai tsaye. Shafin sauka shi ne fuskar jama'a mai iya yin index na
shafin (duba "SEO").

KudiCircle PWA ce mai sakawa: manifest na web app tare da service worker
mai shafin offline.

- **Shigarwa**: a burauza mai tallafawa, yi amfani da "Install app" / "Add
  to Home Screen". Shigarwa yana buƙatar HTTPS (ko `localhost` don
  haɓakawa); ba za a ba da shi a kan HTTP na fili a adireshin jama'a ba.
- **Halayen offline**: service worker yana adana harsashin app da kadarorin
  tsaye, don haka ziyarar maimaitawa tana ɗorawa da sauri kuma, ba tare da
  haɗi ba, ana nuna harsashin da aka adana / shafin offline maimakon
  kuskuren burauza. Duk abin da ke buƙatar uwar garke — feed, saƙonni,
  walat, ɗorawa — yana buƙatar haɗi kuma kawai yana gazawa/sake gwadawa har
  sai ka koma layi; ba a jera ayyuka offline.
- **Manufar cache**: service worker yana adana kadarorin tsaye; ba a ba da
  amsoshin API da aka tabbatar daga cache, don haka ba a taɓa nuna bayanan
  mai amfani guda ɗaya ga wani daga cache na na'ura da aka raba. Bayan
  turawa, sabon service worker yana karɓa a ziyara ta gaba — idan abokin
  ciniki ya yi kama da tsoho, rufe kuma sake buɗe app, ko yi hard-refresh /
  share bayanan shafi don domain.

## Shigar demo

Don demos da hotunan allo, shigar da asusu da abun ciki na samfuri don feed,
directory na freelancer da kasuwa kada su zama fanko:

```bash
SEED_DEMO=true ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
# or, equivalently, pass the flag when starting:
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server -seed
```

- Asusun demo ana iya gane su: sunayen masu amfani suna farawa da `demo_`
  kuma adireshin imel suna kan domain `@demo.kudicircle.local`, tare da
  abun cikin zamantakewa/aikin freelance na samfuri da aka haɗa da su.
- Kuɗin demo na cikin littafin lissafi ne kawai; kada a yi seed a
  samarwa da masu amfani na gaske.
- Shigar da misali sabo/na demo, ba bayanan bayanai na samarwa tare da masu
  amfani na gaske ba, kuma kashe `SEED_DEMO` (sauke `-seed`) da zarar an
  shigar don sake farawa kada su sake shigarwa.
- Wannan daban ne da `DEMO_MODE=true`, wanda kawai ke ƙirƙirar admin na
  demo guda ɗaya a bayanan bayanai mara komai (duba teburin env a sama).

### Cire bayanan demo

Kada kawai ka goge layukan demo. Littafin lissafin walat **na ƙarawa kaɗai**
ne (double-entry; gyare-gyare juyawa ne), don haka goge masu amfani na demo
ko entries na littafi zai rashin daidaita littattafai kuma ya karya
binciken "Check books". Maimakon haka, haramta/ɓoye asusun demo kuma ka bar
littafin lissafi cikakke:

```sql
-- Identify demo users first:
SELECT id, username, email, is_banned
FROM users
WHERE email LIKE '%@demo.kudicircle.local';

-- Ban them (prevents sign-in; banned users are excluded from people
-- lists, search and the freelancer directory) and kill their sessions.
-- The admin UI's ban action does the same thing.
UPDATE users SET is_banned = 1
WHERE email LIKE '%@demo.kudicircle.local';
DELETE FROM sessions
WHERE user_id IN (SELECT id FROM users
                  WHERE email LIKE '%@demo.kudicircle.local');
```

Gudanar da wancan tare da uwar garke a tsaye, ko yi amfani da UI na admin.
Ana iya goge/dakatar da posts, services da jobs na demo ta sarrafawar admin
da mai shi na yau da kullun idan kana son su fita daga gani; duk ma'aunin
demo suna kasancewa a littafin lissafi a matsayin tarihi. Idan
kana buƙatar farawa mai tsafta da gaske, maido backup na kafin shigarwa
(duba a ƙasa) ko fara daga `DATA_DIR` sabo — wancan shi ne hanya ɗaya da
aka tallafa don sa kuɗin demo ya ɓace.

## Backups & sa ido

Kayan aiki suna rayuwa a `deploy/`; cikakken littafin gudu a
[`deploy/BACKUP.md`](deploy/BACKUP.md):

| Fayil | Manufa |
| --- | --- |
| `deploy/backup.sh` | Backup na yau da kullun: backup na SQLite a layi mai amincin WAL (sqlite3 CLI `.backup`, in ba haka API na backup na sqlite3 na python3), `PRAGMA integrity_check` a kwafin, an yi gzip tare da sidecar na SHA-256, tare da `uploads/` da `private_uploads/` a matsayin `tar.gz`. Yana riƙe sabbin saiti 14. Yana da aminci a gudu yayin da uwar garke take sama. |
| `deploy/kudicircle-backup.service` / `.timer` | systemd oneshot + timer na yau da kullun (`Persistent=true`, jinkirin bazuwar) da ke gudanar da backup a matsayin `ubuntu`. |
| `deploy/healthcheck.sh` | Yana bincika `/healthz` (tsari sama) da `/readyz` (tsari + bayanan bayanai) tare da lokacin ƙarewa; fita 0/1, webhook na gazawa na zaɓi. |
| `deploy/restore.sh` | Yana maido DB na backup da aka zaɓa (`.db.gz` ko `.db` na gado) tare da duba checksum + mutunci, tabbatarwa, ƙin uwar garke mai gudu, da kwafin kafin maido da aka riƙe. |
| `deploy/uptime-alert.sh` + `kudicircle-uptime.service` / `.timer` | Kowane minti 5: duban `/healthz` na gida + na jama'a, diski, da sabis; yana aika imel ga admin ta `~/mercureal-chat/smtp.env` a canjin yanayi kaɗai (DOWN ɗaya, RECOVERED ɗaya). Log: `~/mercureal-chat/logs/uptime.log`. |

Fayilolin backup suna da hatimin lokaci (UTC):
`circle-YYYYMMDDTHHMMSSZ.db.gz` (+ sidecar na `.sha256`),
`uploads-YYYYMMDDTHHMMSSZ.tar.gz`,
`private_uploads-YYYYMMDDTHHMMSSZ.tar.gz`, an ƙirƙira yanayi `0600` —
`private_uploads` yana ƙunshe da fayilolin isarwa na kwangila na sirri, don
haka ka ɗauki kowane backup a matsayin mai hankali. Juyawa yana riƙe sabbin
saitin backup 14 kuma yana goge fayiloli masu dacewa da waɗannan sunaye
kaɗai. Admins na iya saukar da sabon backup na DB daga
`GET /api/admin/backup/latest` (admin da ya shiga kaɗai; an yi log ɗin
bincike).

Yanayin `backup.sh`: `DATA_DIR` (tsohuwa `~/mercureal-chat/data`),
`BACKUP_DIR` (tsohuwa `~/mercureal-chat/backups`), `RETENTION_COUNT`
(tsohuwa `14`; `0` yana riƙe komai), `RETENTION_DAYS` (iyakar shekaru
ƙarin zaɓi, ba a saita ba ta tsohuwa). Idan babu sqlite3 CLI ko python3
yana ƙin kwafin bayanan bayanai na WAL mai rai; shigar da sqlite3
(`sudo apt install sqlite3`), ko tsayar da uwar garke kuma sake gudu tare da
`STOPPED_COPY=1` don kwafin fili da ba a tabbatar ba (an adana a matsayin
`*.db.unverified`, fita ba sifili ba don ka lura).

### Shigar da timer na backup na yau da kullun (VM)

Hanyoyi a cikin units suna ɗauka tsarin VM `/home/ubuntu/mercureal-chat/`
tare da bayanai a `/home/ubuntu/mercureal-chat/data/`; gyara units da farko
idan checkout ɗinka yana rayuwa a wani wuri.

```bash
cd ~/mercureal-chat
chmod +x deploy/backup.sh deploy/healthcheck.sh deploy/restore.sh deploy/uptime-alert.sh
sudo cp deploy/kudicircle-backup.service deploy/kudicircle-backup.timer \
        deploy/kudicircle-uptime.service deploy/kudicircle-uptime.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now kudicircle-backup.timer kudicircle-uptime.timer
systemctl list-timers 'kudicircle-*' --no-pager  # next scheduled runs
sudo systemctl start kudicircle-backup.service  # test run right now
journalctl -u kudicircle-backup.service -n 50 --no-pager
ls -lh ~/mercureal-chat/backups/
```

### Maido

Unit na uwar garke a VM shi ne `mercureal-chat` (tsohuwar script; wuce
`SERVICE_NAME` idan naka ya bambanta — script kuma yana ƙin gudu yayin da
tsarin `circle-server` yake raye):

```bash
sudo systemctl stop mercureal-chat
FORCE=1 SERVICE_NAME=mercureal-chat \
  ~/mercureal-chat/deploy/restore.sh \
  ~/mercureal-chat/backups/circle-YYYYMMDDTHHMMSSZ.db.gz
# Optional: matching uploads from the same timestamp
tar -xzf ~/mercureal-chat/backups/uploads-YYYYMMDDTHHMMSSZ.tar.gz \
    -C ~/mercureal-chat/data
tar -xzf ~/mercureal-chat/backups/private_uploads-YYYYMMDDTHHMMSSZ.tar.gz \
    -C ~/mercureal-chat/data
sudo systemctl start mercureal-chat
~/mercureal-chat/deploy/healthcheck.sh
```

Ba tare da `FORCE=1` ba script yana neman ka rubuta `RESTORE` ta hulɗa
(kuma yana ƙi a harsashi mara hulɗa). Yana duba mutuncin backup kafin taɓa
komai kuma yana riƙe bayanan bayanai da aka maye gurbinsu a matsayin
`circle.db.pre-restore-<timestamp>` a `DATA_DIR` — goge wancan kwafin
bayan uwar garke da aka maido ta duba kaɗai.

### Healthcheck

```bash
~/mercureal-chat/deploy/healthcheck.sh
# env: BASE_URL (default http://127.0.0.1:8080), TIMEOUT_SECONDS (default 5),
#      HEALTHCHECK_WEBHOOK_URL (optional; POSTs JSON on failure only,
#      containing service/status/base_url/failed_checks/timestamp — no secrets)
```

Misalin Cron (kowane minti 5, log zuwa fayil):

```cron
*/5 * * * * BASE_URL=http://127.0.0.1:8080 /home/ubuntu/mercureal-chat/deploy/healthcheck.sh >> /home/ubuntu/mercureal-chat/healthcheck.log 2>&1
```

Ko systemd: ƙirƙiri `/etc/systemd/system/kudicircle-healthcheck.service`
(`Type=oneshot`, `User=ubuntu`,
`ExecStart=/home/ubuntu/mercureal-chat/deploy/healthcheck.sh`) da `.timer`
mai dacewa tare da `OnCalendar=*:0/5` da `WantedBy=timers.target`, sannan
`sudo systemctl daemon-reload && sudo systemctl enable --now
kudicircle-healthcheck.timer`. Idan ka saita `HEALTHCHECK_WEBHOOK_URL`,
ka fi son `EnvironmentFile=` mai yanayi `0600` fiye da sanya URL mai ɗauke
da alama kai tsaye a cikin unit. Duba sakamako tare da
`journalctl -u kudicircle-healthcheck.service`.

Lura tsohuwar `BASE_URL` tana bincika uwar garke kai tsaye a localhost,
wanda shi ne abin da kake so don "shin app da kanta tana sama". Nuna
`BASE_URL` zuwa URL na HTTPS na jama'a maimakon haka idan kuma kana son
kama gazawar proxy/rami/DNS.

### Faɗakarwar uptime (imel a canjin yanayi)

`deploy/uptime-alert.sh` yana gudu kowane minti 5 ta
`kudicircle-uptime.timer`: `http://localhost:8080/healthz` na gida,
`https://kudicircle.qd.je/healthz` na jama'a, amfani da diski (<85%),
da units na `mercureal-chat` + `caddy`. Yana aika imel ga admin ta
amfani da `~/mercureal-chat/smtp.env` lokacin da saitin duban da ke
gazawa ya canza kaɗai (DOWN ɗaya, RECOVERED ɗaya — babu spam), yana yin
log ɗin kowane gudu zuwa `~/mercureal-chat/logs/uptime.log`, kuma yana
riƙe yanayi a `~/mercureal-chat/.uptime-state`. Gwada tare da
`deploy/uptime-alert.sh --dry-run` (babu imel) ko `--test-alert`
(imel na TEST ɗaya mai lakabi). Yana gudu a VM, don haka ba zai iya
ba da rahoton cikakken asarar VM — ƙara mai sa ido na waje don haka. Duba
`deploy/BACKUP.md`.

### Kwafi backups daga VM

Backups a VM ɗaya ba sa tsira daga asarar VM. Ka kwafi
`~/mercureal-chat/backups/` a kai a kai zuwa wani wuri — wata na'ura,
ajiyar abu, diski a gida — misali daga waccan na'ura:

```bash
rsync -a ubuntu@YOUR_VM:~/mercureal-chat/backups/ ./kudicircle-backups/
```

Ka yi ɓoye kafin sanya backups a ajiyar ɓangare na uku (suna ƙunshe da
fayilolin isarwa na sirri da hashes na kalmar sirri), riƙe aƙalla kwafi
ɗaya da VM da kanta ba za ta iya gogewa ba, kuma gwada maido lokaci-lokaci
— backup da ba a gwada ba fata ce, ba backup ba.

## SEO

Asalin jama'a na canonical shi ne **https://kudicircle.qd.je**. URLs na
cikakke (hanyar canonical, Open Graph / Twitter `og:url` da hoto, layin
`Sitemap:` a `robots.txt`, da kowane `<loc>` a `sitemap.xml`) suna nuna
can, kuma uwar garke tana saita `PUBLIC_BASE_URL=https://kudicircle.qd.je`
don imel na tabbatarwa, rabawa da hanyoyin haɗi na tabbatar da invoice su
dace. https://kudicircle.duckdns.org ana riƙe shi yana aiki a matsayin
adireshin madadin kaɗai. Tabbatar da `/robots.txt` da `/sitemap.xml` a
domain na canonical bayan turawa. Hanyoyin app da aka tabbatar ba shafukan
jama'a ba ne kuma ba su cikin sitemap.

## Tuntuɓa

Ahmad Nasir Sadiq, MercuReal Tech Solutions — sadiqahmadnasir7@gmail.com ·
WhatsApp https://wa.me/2347083947529 · https://mercurealtechsolutions.gt.tc
