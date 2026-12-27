import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, btn, btnGhost, card, toast } from './ui'
import { useI18n } from './i18n'
import { track } from './analytics'

// Escrow game (onboarding): native React port of the approved demo
// (kudicircle-escrow-game.html). 6 demo jobs + cash-out, EN/HA, demo
// money only — no real money, wallet, escrow or points are touched.
// Rules taught are the live ones: client funds escrow first, deliver,
// release minus 5% commission; cash-out minimum ₦500, fee ₦100,
// admin-approved. Finishing saves progress via
// POST /api/me/onboarding/escrow-game/complete (best score kept) and
// earns the computed 🎮 Escrow Graduate badge. Skipping is free and
// blocks nothing; replay lives in More → Escrow game.

type Lang = 'en' | 'ha'
type Local = Record<Lang, string>
type GameOption = {
  text: Local; kind: 'good' | 'bad' | 'neutral'; outcome: Local; lesson: Local
  wallet: number; commission: number; scam: number; vanished: number; trust: number
  escrowAfter: number | null; action: string | null; retry: boolean; next: number
}
type Scene = {
  job: number; client: string; what: Local; amount: number; escrow: number
  stage: Local; msg: Local; cashout?: boolean; options: GameOption[]
}
type UiText = {
  demo: string; title: string; sub: string; rule: string; steps: string[]
  howTitle: string; how: string[]; start: string; source: string
  wallet: string; escrow: string; trust: string; job: string; of: string
  cashoutStage: string; vaultLocked: string; vaultEmpty: string
  vaultNoteLocked: string; vaultNoteEmpty: string; choose: string
  good: string; bad: string; neutral: string; cont: string; retry: string
  chipWallet: string; chipCommission: string; chipScam: string
  chipVanished: string; chipTrust: string; chipCashed: string; chipFee: string
  endTitleWin: string; endTitleLose: string; endSub: string
  tCashed: string; tWallet: string; tCommission: string; tLost: string
  tCorrect: string; lessonsTitle: string; lessons: string[]; replay: string
}

const UI = {
 "en": {
  "demo": "DEMO · Play money only — no real money, no real users",
  "title": "Learn escrow by playing",
  "sub": "You are the freelancer. 6 demo jobs will come. Your choices decide if you keep the money — or lose it to a vanished client or a scam.",
  "rule": "The one rule: the client funds escrow first, then you deliver, then the money is released. KudiCircle takes 5% commission at release.",
  "steps": [
   "1 · Fund escrow",
   "2 · Deliver",
   "3 · Release −5%"
  ],
  "howTitle": "How to play (2 minutes)",
  "how": [
   "<b>Read</b> what the demo client says.",
   "<b>Tap</b> what you would do. Watch your wallet, the escrow vault and your trust.",
   "<b>Finish</b> all 6 jobs, then cash out. Replay to beat your score."
  ],
  "start": "Start game",
  "source": "Rules from KudiCircle: client funds escrow before work, 5% commission on release, cash-out minimum ₦500 with ₦100 fee, admin-approved. All clients and money here are demo.",
  "wallet": "Your wallet",
  "escrow": "In escrow",
  "trust": "Trust",
  "job": "Job",
  "of": "of",
  "cashoutStage": "Final step · Cash-out",
  "vaultLocked": "locked in escrow",
  "vaultEmpty": "Nothing in escrow",
  "vaultNoteLocked": "Neither side can take it until delivery, release or dispute decides.",
  "vaultNoteEmpty": "No protection yet. Work started now is work at risk.",
  "choose": "What do you do?",
  "good": "Safe choice",
  "bad": "That cost you",
  "neutral": "Blocked — no money moved",
  "cont": "Continue",
  "retry": "Try again",
  "chipWallet": "Wallet",
  "chipCommission": "Commission 5%",
  "chipScam": "Lost to scam",
  "chipVanished": "Vanished job",
  "chipTrust": "Trust −1",
  "chipCashed": "Cashed out",
  "chipFee": "Cash-out fee",
  "endTitleWin": "You kept your money safe",
  "endTitleLose": "Escrow would have saved you",
  "endSub": "Here is what your choices did — the same rules protect real jobs on KudiCircle.",
  "tCashed": "Cashed out (demo)",
  "tWallet": "Left in wallet",
  "tCommission": "Commission paid (5%)",
  "tLost": "Lost to scams / vanished",
  "tCorrect": "Safe choices",
  "lessonsTitle": "The 5 lessons",
  "lessons": [
   "Fund first: never start work before escrow is funded.",
   "Deliver inside KudiCircle so your proof is recorded.",
   "No unlock fee, no OTP, no password — ever. Release needs none of them.",
   "Dispute? Escrow stays locked while proof decides. Don't refund in panic.",
   "5% commission is cheaper than a vanished client. Cash-out: min ₦500, fee ₦100."
  ],
  "replay": "Play again (same jobs)"
 },
 "ha": {
  "demo": "DEMO · Kuɗin wasa kaɗai — ba kuɗi na gaske ba, ba masu amfani na gaske ba",
  "title": "Koyi escrow ta hanyar wasa",
  "sub": "Kai ne mai yin aiki (freelancer). Ayyukan wasa 6 za su zo. Zaɓinka zai yanke ko za ka kiyaye kuɗi — ko ka rasa shi ga mai aiki da ya ɓace ko mai zamba.",
  "rule": "Doka ɗaya: mai aiki ya saka kuɗi a escrow da farko, sannan ka miƙa aiki, sannan a saki kuɗi. KudiCircle na ɗaukar kwamishin 5% lokacin sakin kuɗi.",
  "steps": [
   "1 · Saka escrow",
   "2 · Miƙa aiki",
   "3 · Saki kuɗi −5%"
  ],
  "howTitle": "Yadda ake wasa (minti 2)",
  "how": [
   "<b>Karanta</b> abin da mai aikin wasa ya ce.",
   "<b>Danna</b> abin da za ka yi. Ka kalli wallet ɗinka, ajiyar escrow da amincinka.",
   "<b>Gama</b> ayyuka 6, sannan ka cire kuɗi. Ka sake wasa domin ka fi makinka."
  ],
  "start": "Fara wasa",
  "source": "Dokoki daga KudiCircle: mai aiki na saka escrow kafin aiki, kwamishin 5% lokacin sakin kuɗi, mafi ƙarancin cire kuɗi ₦500 da kuɗin cirewa ₦100, admin na amincewa. Duk masu aiki da kuɗi a nan na wasa ne.",
  "wallet": "Wallet ɗinka",
  "escrow": "A escrow",
  "trust": "Aminci",
  "job": "Aiki",
  "of": "na",
  "cashoutStage": "Mataki na ƙarshe · Cire kuɗi",
  "vaultLocked": "a kulle a escrow",
  "vaultEmpty": "Babu komai a escrow",
  "vaultNoteLocked": "Babu ɓangaren da zai iya ɗauka sai miƙa aiki, sakin kuɗi ko dispute ya yanke.",
  "vaultNoteEmpty": "Babu kariya tukuna. Aikin da aka fara yanzu na cikin haɗari.",
  "choose": "Me za ka yi?",
  "good": "Zaɓi mai tsaro",
  "bad": "Wannan ya jawo asara",
  "neutral": "An toshe — ba a motsa kuɗi ba",
  "cont": "Ci gaba",
  "retry": "Sake gwadawa",
  "chipWallet": "Wallet",
  "chipCommission": "Kwamishin 5%",
  "chipScam": "An rasa ga zamba",
  "chipVanished": "Aikin da ya ɓace",
  "chipTrust": "Aminci −1",
  "chipCashed": "An cire kuɗi",
  "chipFee": "Kuɗin cirewa",
  "endTitleWin": "Ka kiyaye kuɗinka lafiya",
  "endTitleLose": "Escrow da ya cece ka",
  "endSub": "Ga abin da zaɓinka ya yi — dokoki iri ɗaya na kare ayyuka na gaske a KudiCircle.",
  "tCashed": "An cire (wasa)",
  "tWallet": "Ya rage a wallet",
  "tCommission": "Kwamishin da aka biya (5%)",
  "tLost": "An rasa ga zamba / ɓacewa",
  "tCorrect": "Zaɓi mai tsaro",
  "lessonsTitle": "Darussa 5",
  "lessons": [
   "Saka kuɗi da farko: kada ka fara aiki kafin a saka escrow.",
   "Ka miƙa aiki a cikin KudiCircle domin a rubuta shaidarka.",
   "Babu kuɗin buɗewa, babu OTP, babu password — ko kaɗan. Sakin kuɗi ba ya buƙatar su.",
   "Dispute? Escrow na ci gaba da kulle yayin da shaida ke yanke hukunci. Kada ka dawo da kuɗi cikin tsoro.",
   "Kwamishin 5% ya fi arha fiye da mai aiki da ya ɓace. Cire kuɗi: mafi ƙaranci ₦500, kuɗi ₦100."
  ],
  "replay": "Sake wasa (ayyuka iri ɗaya)"
 }
} as unknown as Record<Lang, UiText>

const SCENES = [
 {
  "job": 1,
  "client": "Amina",
  "what": {
   "en": "Logo design",
   "ha": "Zanen logo"
  },
  "amount": 10000,
  "escrow": 0,
  "stage": {
   "en": "Job 1 of 6 · Before work starts",
   "ha": "Aiki 1 na 6 · Kafin a fara aiki"
  },
  "msg": {
   "en": "“I need a logo today. Start now — I'll pay after I see it.”",
   "ha": "“Ina son logo yau. Fara yanzu — zan biya bayan na gani.”"
  },
  "options": [
   {
    "text": {
     "en": "Start work now, trust her to pay later",
     "ha": "Fara aiki yanzu, ka amince za ta biya daga baya"
    },
    "kind": "bad",
    "outcome": {
     "en": "You delivered the logo. Amina stopped replying. No escrow = no protection. You earned ₦0.",
     "ha": "Ka miƙa logo. Amina ta daina amsawa. Babu escrow = babu kariya. Ka samu ₦0."
    },
    "lesson": {
     "en": "Work first, pay later is where freelancers get vanished on.",
     "ha": "Aiki da farko, biya daga baya — nan ake ɓace wa mai aiki."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 10000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 2
   },
   {
    "text": {
     "en": "Ask her to fund escrow first, then start",
     "ha": "Ka ce ta saka kuɗi a escrow da farko, sannan ka fara"
    },
    "kind": "good",
    "outcome": {
     "en": "Amina funded ₦10,000. It is locked — she cannot take it back, and you cannot take it yet.",
     "ha": "Amina ta saka ₦10,000. A kulle yake — ba za ta iya kwashewa ba, kai ma ba za ka iya ɗauka tukuna ba."
    },
    "lesson": {
     "en": "Funded escrow is the green light to start work.",
     "ha": "Escrow da aka saka shi ne alamar fara aiki."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 10000,
    "action": null,
    "retry": false,
    "next": 1
   },
   {
    "text": {
     "en": "Ask for a direct bank transfer first",
     "ha": "Ka nemi tura kuɗi kai tsaye zuwa banki da farko"
    },
    "kind": "bad",
    "outcome": {
     "en": "She sent a fake transfer-alert screenshot. No money arrived. Job cancelled — ₦0 earned.",
     "ha": "Ta aiko hoton ƙarya na alert. Babu kuɗin da ya shigo. An soke aiki — ka samu ₦0."
    },
    "lesson": {
     "en": "A screenshot is not money. An escrow balance is.",
     "ha": "Hoto ba kuɗi ba ne. Ma'aunin escrow shi ne kuɗi."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 10000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 2
   }
  ]
 },
 {
  "job": 1,
  "client": "Amina",
  "what": {
   "en": "Logo design",
   "ha": "Zanen logo"
  },
  "amount": 10000,
  "escrow": 10000,
  "stage": {
   "en": "Job 1 of 6 · Escrow funded",
   "ha": "Aiki 1 na 6 · An saka escrow"
  },
  "msg": {
   "en": "Escrow funded: ₦10,000 locked. Amina is waiting for the logo.",
   "ha": "An saka escrow: ₦10,000 a kulle. Amina na jiran logo."
  },
  "options": [
   {
    "text": {
     "en": "Deliver the logo inside KudiCircle",
     "ha": "Ka miƙa logo a cikin KudiCircle"
    },
    "kind": "good",
    "outcome": {
     "en": "Amina approved and released. ₦10,000 − 5% commission (₦500) = ₦9,500 in your wallet.",
     "ha": "Amina ta amince ta saki kuɗi. ₦10,000 − kwamishin 5% (₦500) = ₦9,500 a wallet ɗinka."
    },
    "lesson": {
     "en": "Release happens after delivery — commission is taken then.",
     "ha": "Ana sakin kuɗi bayan miƙa aiki — a lokacin ake ɗaukar kwamishin."
    },
    "wallet": 9500,
    "commission": 500,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 2
   },
   {
    "text": {
     "en": "Send final files on WhatsApp before release",
     "ha": "Ka aika fayil ɗin ƙarshe ta WhatsApp kafin a saki kuɗi"
    },
    "kind": "bad",
    "outcome": {
     "en": "Amina used the logo, then disputed: “nothing was delivered in the app.” No proof in KudiCircle — escrow refunded. ₦0.",
     "ha": "Amina ta yi amfani da logo, sannan ta yi dispute: “ba a miƙa komai a app ba.” Babu shaida a KudiCircle — an dawo da escrow. ₦0."
    },
    "lesson": {
     "en": "Deliver inside the app so your proof is recorded.",
     "ha": "Ka miƙa a cikin app domin a rubuta shaidarka."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 10000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 2
   },
   {
    "text": {
     "en": "Mark delivered without sending anything",
     "ha": "Ka yi alamar an miƙa ba tare da aika komai ba"
    },
    "kind": "bad",
    "outcome": {
     "en": "Amina disputed. No file, no proof — escrow refunded and your trust dropped. ₦0.",
     "ha": "Amina ta yi dispute. Babu fayil, babu shaida — an dawo da escrow, amincinka ya ragu. ₦0."
    },
    "lesson": {
     "en": "Fake delivery loses the dispute — and trust.",
     "ha": "Miƙa aikin ƙarya na rasa dispute — da aminci."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 10000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 2
   }
  ]
 },
 {
  "job": 2,
  "client": "Musa",
  "what": {
   "en": "Event flyer",
   "ha": "Flyer na taro"
  },
  "amount": 4000,
  "escrow": 4000,
  "stage": {
   "en": "Job 2 of 6 · After delivery",
   "ha": "Aiki 2 na 6 · Bayan miƙa aiki"
  },
  "msg": {
   "en": "You delivered the flyer. Musa: “Pay a ₦2,000 unlock fee, or send me your OTP, so I can release the ₦4,000.”",
   "ha": "Ka miƙa flyer. Musa: “Biya kuɗin buɗewa ₦2,000, ko ka aiko min OTP ɗinka, domin in saki ₦4,000.”"
  },
  "options": [
   {
    "text": {
     "en": "Pay the ₦2,000 unlock fee",
     "ha": "Ka biya kuɗin buɗewa ₦2,000"
    },
    "kind": "bad",
    "outcome": {
     "en": "There is no unlock fee. Musa took your ₦2,000 and vanished. The escrow was never his to unlock.",
     "ha": "Babu kuɗin buɗewa. Musa ya karɓi ₦2,000 ɗinka ya ɓace. Escrow ba nasa ba ne da zai buɗe."
    },
    "lesson": {
     "en": "Anyone asking a fee to release escrow is scamming.",
     "ha": "Duk mai neman kuɗi domin sakin escrow mai zamba ne."
    },
    "wallet": -2000,
    "commission": 0,
    "scam": 2000,
    "vanished": 0,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 3
   },
   {
    "text": {
     "en": "Send him the OTP",
     "ha": "Ka aiko masa OTP"
    },
    "kind": "bad",
    "outcome": {
     "en": "OTP is your account key. ₦3,000 left your wallet before you could lock it.",
     "ha": "OTP makullin asusunka ne. ₦3,000 ya fita daga wallet ɗinka kafin ka kulle shi."
    },
    "lesson": {
     "en": "Never share OTP or password. KudiCircle will never ask.",
     "ha": "Kada ka ba da OTP ko password. KudiCircle ba zai taɓa nema ba."
    },
    "wallet": -3000,
    "commission": 0,
    "scam": 3000,
    "vanished": 0,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 3
   },
   {
    "text": {
     "en": "Refuse, report him, wait for release in the app",
     "ha": "Ka ƙi, ka kai rahoto, ka jira sakin kuɗi a app"
    },
    "kind": "good",
    "outcome": {
     "en": "Report filed. Escrow released after review: ₦4,000 − 5% (₦200) = ₦3,800 in your wallet.",
     "ha": "An kai rahoto. An saki escrow bayan bincike: ₦4,000 − 5% (₦200) = ₦3,800 a wallet ɗinka."
    },
    "lesson": {
     "en": "Real release needs no fee and no OTP.",
     "ha": "Sakin kuɗi na gaske ba ya buƙatar kuɗi ko OTP."
    },
    "wallet": 3800,
    "commission": 200,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 3
   }
  ]
 },
 {
  "job": 3,
  "client": "Fatima",
  "what": {
   "en": "Website banner",
   "ha": "Banner na website"
  },
  "amount": 20000,
  "escrow": 20000,
  "stage": {
   "en": "Job 3 of 6 · Client disputes",
   "ha": "Aiki 3 na 6 · Mai aiki na dispute"
  },
  "msg": {
   "en": "Escrow ₦20,000 funded. You delivered the banner exactly as briefed. Fatima: “Not what I wanted — refund me now!”",
   "ha": "An saka escrow ₦20,000. Ka miƙa banner kamar yadda aka umarta. Fatima: “Ba abin da nake so ba ne — ka dawo min da kuɗi yanzu!”"
  },
  "options": [
   {
    "text": {
     "en": "Refund everything immediately",
     "ha": "Ka dawo da duka kuɗi nan take"
    },
    "kind": "bad",
    "outcome": {
     "en": "Fatima kept the banner and got her ₦20,000 back. You did the work for ₦0.",
     "ha": "Fatima ta riƙe banner, ta karɓi ₦20,000 ɗinta. Ka yi aiki a banza ₦0."
    },
    "lesson": {
     "en": "An instant refund gives away work you already did.",
     "ha": "Dawo da kuɗi nan take na ba da aikin da ka riga ka yi kyauta."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 20000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 4
   },
   {
    "text": {
     "en": "Open a dispute with the brief + delivered file as proof",
     "ha": "Ka buɗe dispute da umarni + fayil da ka miƙa a matsayin shaida"
    },
    "kind": "good",
    "outcome": {
     "en": "Escrow stayed locked during review — neither side could grab it. Your proof matched the brief: released ₦20,000 − 5% (₦1,000) = ₦19,000.",
     "ha": "Escrow ya ci gaba da kulle yayin bincike — babu ɓangaren da zai iya kwashewa. Shaidarka ta dace da umarni: an saki ₦20,000 − 5% (₦1,000) = ₦19,000."
    },
    "lesson": {
     "en": "Dispute means the money waits while proof decides.",
     "ha": "Dispute na nufin kuɗi na jira yayin da shaida ke yanke hukunci."
    },
    "wallet": 19000,
    "commission": 1000,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 4
   },
   {
    "text": {
     "en": "Insult her and abandon the job",
     "ha": "Ka zage ta ka bar aiki"
    },
    "kind": "bad",
    "outcome": {
     "en": "The dispute was decided without your proof. Escrow refunded, trust dropped. ₦0.",
     "ha": "An yanke dispute ba tare da shaidarka ba. An dawo da escrow, aminci ya ragu. ₦0."
    },
    "lesson": {
     "en": "Proof wins disputes. Insults lose them.",
     "ha": "Shaida ke cin dispute. Zagi na rasa shi."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 20000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 4
   }
  ]
 },
 {
  "job": 4,
  "client": "Ibrahim",
  "what": {
   "en": "Social media posts",
   "ha": "Posts na social media"
  },
  "amount": 6000,
  "escrow": 0,
  "stage": {
   "en": "Job 4 of 6 · Before work starts",
   "ha": "Aiki 4 na 6 · Kafin a fara aiki"
  },
  "msg": {
   "en": "“Let's leave KudiCircle. WhatsApp me — no 5% commission, I'll pay direct after the posts.”",
   "ha": "“Mu bar KudiCircle. Ka yi min WhatsApp — babu kwamishin 5%, zan biya kai tsaye bayan posts.”"
  },
  "options": [
   {
    "text": {
     "en": "Go to WhatsApp and deliver there",
     "ha": "Ka je WhatsApp ka miƙa aiki a can"
    },
    "kind": "bad",
    "outcome": {
     "en": "Ibrahim used the posts and vanished. Saving 5% cost you 100% — ₦6,000 gone.",
     "ha": "Ibrahim ya yi amfani da posts ya ɓace. Gujewa 5% ya jawo rasa 100% — ₦6,000 ya tafi."
    },
    "lesson": {
     "en": "Off-platform, there is no escrow to protect you.",
     "ha": "A wajen platform, babu escrow da zai kare ka."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 6000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 5
   },
   {
    "text": {
     "en": "Ask for half by direct transfer first",
     "ha": "Ka nemi rabi ta tura kuɗi kai tsaye da farko"
    },
    "kind": "bad",
    "outcome": {
     "en": "Fake alert screenshot again. You delivered, Ibrahim vanished. ₦0.",
     "ha": "Hoton alert na ƙarya kuma. Ka miƙa aiki, Ibrahim ya ɓace. ₦0."
    },
    "lesson": {
     "en": "Half-direct is still unprotected. Escrow or nothing.",
     "ha": "Rabi kai tsaye har yanzu babu kariya. Escrow ko babu."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 6000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 5
   },
   {
    "text": {
     "en": "Stay in KudiCircle: fund escrow first",
     "ha": "Ka zauna a KudiCircle: a saka escrow da farko"
    },
    "kind": "good",
    "outcome": {
     "en": "Funded ₦6,000 → you delivered → released ₦6,000 − 5% (₦300) = ₦5,700. The 5% bought protection.",
     "ha": "An saka ₦6,000 → ka miƙa aiki → an saki ₦6,000 − 5% (₦300) = ₦5,700. Kwamishin 5% ya sayi kariya."
    },
    "lesson": {
     "en": "5% is cheaper than a vanished client.",
     "ha": "5% ya fi arha fiye da mai aiki da ya ɓace."
    },
    "wallet": 5700,
    "commission": 300,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 5
   }
  ]
 },
 {
  "job": 5,
  "client": "Zainab",
  "what": {
   "en": "CV writing",
   "ha": "Rubuta CV"
  },
  "amount": 3000,
  "escrow": 3000,
  "stage": {
   "en": "Job 5 of 6 · Escrow funded",
   "ha": "Aiki 5 na 6 · An saka escrow"
  },
  "msg": {
   "en": "Escrow ₦3,000 funded. Zainab: “Mark delivered now, before writing the CV. I'll release fast — trust me.”",
   "ha": "An saka escrow ₦3,000. Zainab: “Yi alamar an miƙa yanzu, kafin ka rubuta CV. Zan saki da sauri — ka amince da ni.”"
  },
  "options": [
   {
    "text": {
     "en": "Write the CV, deliver it, then release",
     "ha": "Ka rubuta CV, ka miƙa, sannan a saki kuɗi"
    },
    "kind": "good",
    "outcome": {
     "en": "Delivered and approved: ₦3,000 − 5% (₦150) = ₦2,850 in your wallet.",
     "ha": "An miƙa, an amince: ₦3,000 − 5% (₦150) = ₦2,850 a wallet ɗinka."
    },
    "lesson": {
     "en": "Fund → deliver → release. The order protects both sides.",
     "ha": "Saka kuɗi → miƙa aiki → saki kuɗi. Tsarin na kare ɓangarorin biyu."
    },
    "wallet": 2850,
    "commission": 150,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 6
   },
   {
    "text": {
     "en": "Mark delivered now, write it later",
     "ha": "Yi alamar an miƙa yanzu, ka rubuta daga baya"
    },
    "kind": "bad",
    "outcome": {
     "en": "Zainab disputed: nothing was delivered. Escrow refunded, trust dropped. ₦0.",
     "ha": "Zainab ta yi dispute: ba a miƙa komai ba. An dawo da escrow, aminci ya ragu. ₦0."
    },
    "lesson": {
     "en": "Marking delivered early hands the client a winning dispute.",
     "ha": "Alamar miƙa aiki da wuri na ba mai aiki dispute mai nasara."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 3000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 6
   },
   {
    "text": {
     "en": "Ask her to release before you deliver",
     "ha": "Ka ce ta saki kuɗi kafin ka miƙa aiki"
    },
    "kind": "bad",
    "outcome": {
     "en": "Release cannot happen before delivery. Zainab cancelled the job. ₦0.",
     "ha": "Ba a sakin kuɗi kafin miƙa aiki. Zainab ta soke aiki. ₦0."
    },
    "lesson": {
     "en": "No shortcuts either way — the sequence is the protection.",
     "ha": "Babu gajeriyar hanya — tsarin shi ne kariya."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 3000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 6
   }
  ]
 },
 {
  "job": 6,
  "client": "Yusuf",
  "what": {
   "en": "Shop flyer",
   "ha": "Flyer na shago"
  },
  "amount": 15000,
  "escrow": 0,
  "stage": {
   "en": "Job 6 of 6 · Final job",
   "ha": "Aiki 6 na 6 · Aiki na ƙarshe"
  },
  "msg": {
   "en": "Final job: ₦15,000 shop flyer. Yusuf is a new client. Choose the safe order of steps.",
   "ha": "Aiki na ƙarshe: flyer na shago ₦15,000. Yusuf sabon mai aiki ne. Ka zaɓi tsari mai tsaro na matakai."
  },
  "options": [
   {
    "text": {
     "en": "Deliver → fund escrow → release",
     "ha": "Miƙa aiki → saka escrow → saki kuɗi"
    },
    "kind": "bad",
    "outcome": {
     "en": "Yusuf took the flyer and never funded anything. ₦15,000 of work, ₦0 paid.",
     "ha": "Yusuf ya karɓi flyer, bai saka komai ba. Aikin ₦15,000, an biya ₦0."
    },
    "lesson": {
     "en": "Delivery before funding is the vanish trap again.",
     "ha": "Miƙa aiki kafin saka kuɗi tarkon ɓacewa ne kuma."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 15000,
    "trust": -1,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 7
   },
   {
    "text": {
     "en": "Fund escrow → deliver → release",
     "ha": "Saka escrow → miƙa aiki → saki kuɗi"
    },
    "kind": "good",
    "outcome": {
     "en": "Funded ₦15,000 → delivered → released ₦15,000 − 5% (₦750) = ₦14,250. Perfect run.",
     "ha": "An saka ₦15,000 → an miƙa aiki → an saki ₦15,000 − 5% (₦750) = ₦14,250. Wasa mai kyau."
    },
    "lesson": {
     "en": "That order is the whole escrow lesson.",
     "ha": "Wannan tsari shi ne darasin escrow gaba ɗaya."
    },
    "wallet": 14250,
    "commission": 750,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 7
   },
   {
    "text": {
     "en": "Release → deliver → fund escrow",
     "ha": "Saki kuɗi → miƙa aiki → saka escrow"
    },
    "kind": "bad",
    "outcome": {
     "en": "Impossible order — there is nothing to release before funding and delivery. Job cancelled. ₦0.",
     "ha": "Tsari marar yiwuwa — babu abin da za a saki kafin saka kuɗi da miƙa aiki. An soke aiki. ₦0."
    },
    "lesson": {
     "en": "Release is always the last step.",
     "ha": "Sakin kuɗi shi ne mataki na ƙarshe koyaushe."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 15000,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 7
   }
  ]
 },
 {
  "job": 7,
  "client": "KudiCircle",
  "what": {
   "en": "Your demo wallet",
   "ha": "Wallet ɗin wasanka"
  },
  "amount": 0,
  "escrow": 0,
  "cashout": true,
  "stage": {
   "en": "Final step · Cash-out",
   "ha": "Mataki na ƙarshe · Cire kuɗi"
  },
  "msg": {
   "en": "Jobs done. Your demo wallet holds {wallet}. Cash-out minimum is ₦500, the fee is ₦100, and admin approves it.",
   "ha": "An gama ayyuka. Wallet ɗin wasanka na da {wallet}. Mafi ƙarancin cire kuɗi ₦500 ne, kuɗin cirewa ₦100, admin na amincewa."
  },
  "options": [
   {
    "text": {
     "en": "Cash out everything ({wallet})",
     "ha": "Ka cire duka ({wallet})"
    },
    "kind": "good",
    "outcome": {
     "en": "",
     "ha": ""
    },
    "lesson": {
     "en": "",
     "ha": ""
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": null,
    "action": "cashAll",
    "retry": false,
    "next": 8
   },
   {
    "text": {
     "en": "Cash out ₦300 only",
     "ha": "Ka cire ₦300 kaɗai"
    },
    "kind": "neutral",
    "outcome": {
     "en": "Blocked: ₦300 is below the ₦500 cash-out minimum. No fee was taken and no money moved.",
     "ha": "An toshe: ₦300 ya gaza mafi ƙarancin cire kuɗi ₦500. Ba a ɗauki kuɗi ba, ba a motsa kuɗi ba."
    },
    "lesson": {
     "en": "Cash-out minimum is ₦500 — wait until your wallet reaches it.",
     "ha": "Mafi ƙarancin cire kuɗi ₦500 ne — ka jira sai wallet ɗinka ya kai."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": true,
    "next": 7
   },
   {
    "text": {
     "en": "Leave it in the wallet for now",
     "ha": "Ka bar shi a wallet tukuna"
    },
    "kind": "good",
    "outcome": {
     "en": "Money stays safely in your demo wallet. No fee paid. You can cash out later once it is at least ₦500.",
     "ha": "Kuɗi ya zauna lafiya a wallet ɗin wasanka. Ba a biya kuɗin cirewa ba. Za ka iya cirewa daga baya idan ya kai aƙalla ₦500."
    },
    "lesson": {
     "en": "Leaving money in the wallet is always safe — cash out when ready.",
     "ha": "Barin kuɗi a wallet lafiya ne koyaushe — ka cire idan ka shirya."
    },
    "wallet": 0,
    "commission": 0,
    "scam": 0,
    "vanished": 0,
    "trust": 0,
    "escrowAfter": 0,
    "action": null,
    "retry": false,
    "next": 8
   }
  ]
 }
] as unknown as Scene[]

const CASHOUT_MIN = 500
const CASHOUT_FEE = 100

function fmt(n: number): string {
  return `${n < 0 ? '−' : ''}₦${Math.abs(n).toLocaleString('en-NG')}`
}

/** Render the demo's <b>…</b> how-to lines without innerHTML. */
function rich(text: string): ReactNode {
  return text.split(/(<b>.*?<\/b>)/g).map((part, i) =>
    part.startsWith('<b>')
      ? <b key={i} className="text-slate-900 dark:text-white">{part.slice(3, -4)}</b>
      : <span key={i}>{part}</span>)
}

type Run = {
  scene: number; wallet: number; escrow: number; trust: number
  commission: number; scam: number; vanished: number; cashed: number
  correct: number; decisions: number
}
const freshRun = (): Run => ({
  scene: 0, wallet: 0, escrow: SCENES[0].escrow, trust: 3,
  commission: 0, scam: 0, vanished: 0, cashed: 0, correct: 0, decisions: 0,
})

type Feedback = {
  kind: 'good' | 'bad' | 'neutral'; outcome: string; lesson: string
  chips: { cls: string; text: string }[]; retry: boolean; next: number
}

type SaveState = 'idle' | 'saving' | 'saved' | 'error'

export default function EscrowGame({ onExit }: { onExit: () => void }) {
  const { lang: appLang } = useI18n()
  const [lang, setLang] = useState<Lang>(appLang === 'ha' ? 'ha' : 'en')
  const [phase, setPhase] = useState<'intro' | 'game' | 'end'>('intro')
  const [run, setRun] = useState<Run>(freshRun)
  const [feedback, setFeedback] = useState<Feedback | null>(null)
  const [saveState, setSaveState] = useState<SaveState>('idle')
  const [bestScore, setBestScore] = useState<number | null>(null)
  const [alreadyDone, setAlreadyDone] = useState(false)
  const [skipping, setSkipping] = useState(false)
  const savedForRun = useRef(false)
  const u = UI[lang]
  const scene = SCENES[run.scene]
  const fill = (s: string) => s.replace('{wallet}', fmt(run.wallet))

  // Best score / completion so far (badge + replay messaging).
  useEffect(() => {
    api<{ escrowGame?: { completed: boolean; score: number } }>('/api/me/onboarding')
      .then((s) => {
        if (s.escrowGame) {
          setAlreadyDone(s.escrowGame.completed)
          setBestScore(s.escrowGame.score)
        }
      })
      .catch(() => { /* game still plays; save reports its own error */ })
  }, [])

  function start(replay: boolean) {
    savedForRun.current = false
    setSaveState('idle')
    setRun(freshRun())
    setFeedback(null)
    setPhase('game')
    track('escrow_game_start', { lang, replay })
    window.scrollTo({ top: 0 })
  }

  async function skip() {
    if (skipping) return
    setSkipping(true)
    track('escrow_game_skip', { lang, phase })
    try {
      // Backend never hides a completed game; skipping only records
      // the skip for the checklist step. Nothing is blocked.
      await api('/api/me/onboarding/escrow-game/skip-game', { method: 'POST' })
    } catch {
      toast(lang === 'ha' ? 'Ba a ajiye tsallakewa ba — za ka iya sake gwadawa' : 'Skip not saved — you can try again', 'error')
      setSkipping(false)
      return
    }
    onExit()
  }

  async function saveResult(final: Run) {
    if (savedForRun.current) return
    savedForRun.current = true
    setSaveState('saving')
    const score = final.cashed + Math.max(final.wallet, 0)
    try {
      const s = await api<{ escrowGame?: { score: number } }>(
        '/api/me/onboarding/escrow-game/complete', {
          method: 'POST',
          body: JSON.stringify({ score, correct: final.correct, decisions: final.decisions }),
        })
      if (s.escrowGame) setBestScore(s.escrowGame.score)
      setAlreadyDone(true)
      setSaveState('saved')
      track('escrow_game_complete', {
        lang, score, correct: final.correct, decisions: final.decisions, saved: true,
      })
    } catch (e) {
      savedForRun.current = false
      setSaveState('error')
      track('escrow_game_complete', {
        lang, score, correct: final.correct, decisions: final.decisions, saved: false,
      })
      toast(e instanceof Error ? e.message : 'Could not save your game', 'error')
    }
  }

  function choose(opt: GameOption) {
    const next: Run = { ...run, decisions: run.decisions + 1 }
    let kind = opt.kind
    let outcome = opt.outcome[lang]
    let lesson = opt.lesson[lang]
    let retry = opt.retry
    const chips: Feedback['chips'] = []

    if (opt.action === 'cashAll') {
      if (run.wallet >= CASHOUT_MIN) {
        const net = run.wallet - CASHOUT_FEE
        outcome = lang === 'ha'
          ? `Admin ya amince. ${fmt(run.wallet)} − kuɗin cirewa ${fmt(CASHOUT_FEE)} = ${fmt(net)} an cire (wasa).`
          : `Admin approved. ${fmt(run.wallet)} − ${fmt(CASHOUT_FEE)} fee = ${fmt(net)} cashed out (demo).`
        lesson = lang === 'ha'
          ? 'Cire kuɗi: mafi ƙaranci ₦500, kuɗi ₦100, admin na amincewa.'
          : 'Cash-out: minimum ₦500, fee ₦100, admin-approved.'
        chips.push({ cls: 'plus', text: `${u.chipCashed} ${fmt(net)}` })
        chips.push({ cls: 'minus', text: `${u.chipFee} ${fmt(CASHOUT_FEE)}` })
        next.cashed += net
        next.wallet = 0
        next.correct += 1
        retry = false
      } else {
        kind = 'neutral'
        outcome = lang === 'ha'
          ? `An toshe: wallet ɗinka na da ${fmt(run.wallet)}, ƙasa da mafi ƙarancin cire kuɗi ₦500. Ba a motsa kuɗi ba.`
          : `Blocked: your wallet holds ${fmt(run.wallet)}, below the ₦500 cash-out minimum. No money moved.`
        lesson = lang === 'ha'
          ? 'Ka bar shi a wallet, ko ka yi aiki mai tsaro domin ka kai ₦500.'
          : 'Leave it in the wallet, or earn safely until you reach ₦500.'
        retry = true
      }
    } else {
      if (kind === 'good') next.correct += 1
      if (opt.wallet !== 0) {
        next.wallet += opt.wallet
        chips.push({
          cls: opt.wallet > 0 ? 'plus' : 'minus',
          text: `${u.chipWallet} ${opt.wallet > 0 ? '+' : '−'}${fmt(Math.abs(opt.wallet))}`,
        })
      }
      if (opt.commission > 0) {
        next.commission += opt.commission
        chips.push({ cls: '', text: `${u.chipCommission} ${fmt(opt.commission)}` })
      }
      if (opt.scam > 0) {
        next.scam += opt.scam
        chips.push({ cls: 'minus', text: `${u.chipScam} ${fmt(opt.scam)}` })
      }
      if (opt.vanished > 0) {
        next.vanished += opt.vanished
        chips.push({ cls: 'minus', text: `${u.chipVanished} ${fmt(opt.vanished)}` })
      }
      if (opt.trust !== 0) {
        next.trust = Math.max(0, Math.min(3, next.trust + opt.trust))
        chips.push({ cls: 'minus', text: u.chipTrust })
      }
    }
    if (opt.escrowAfter !== null) next.escrow = opt.escrowAfter
    setRun(next)
    setFeedback({ kind, outcome, lesson, chips, retry, next: retry ? run.scene : opt.next })
    window.scrollTo({ top: 0 })
  }

  function continueGame() {
    if (!feedback) return
    if (feedback.next >= SCENES.length) {
      setPhase('end')
      setFeedback(null)
      void saveResult(run)
    } else {
      setRun({ ...run, scene: feedback.next, escrow: SCENES[feedback.next].escrow })
      setFeedback(null)
    }
    window.scrollTo({ top: 0 })
  }

  const kept = run.cashed + Math.max(run.wallet, 0)
  const win = kept > 0 && run.correct >= Math.ceil(run.decisions / 2)
  const jobNow = Math.min(scene.job, 7)

  return (
    <div className="mx-auto w-full max-w-xl">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <span className="rounded-full bg-amber-100 px-3 py-2 text-xs font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
          {u.demo}
        </span>
        <span className="flex items-center gap-2">
          <span className="flex overflow-hidden rounded-full border-2 border-amber-700" role="group" aria-label="Language / Harshe">
            {(['en', 'ha'] as Lang[]).map((l) => (
              <button key={l} type="button" aria-pressed={lang === l} onClick={() => setLang(l)}
                className={`min-h-11 min-w-12 px-3 font-extrabold ${lang === l
                  ? 'bg-amber-700 text-white'
                  : 'bg-white text-amber-700 dark:bg-slate-900 dark:text-amber-300'}`}>
                {l.toUpperCase()}
              </button>
            ))}
          </span>
          {phase !== 'end' && (
            <button type="button" disabled={skipping} onClick={() => void skip()}
              className={`${btnGhost} min-h-11`}>
              {alreadyDone
                ? (lang === 'ha' ? 'Gida' : 'Home')
                : (lang === 'ha' ? 'Tsallake wasa' : 'Skip game')}
            </button>
          )}
        </span>
      </div>

      {phase === 'intro' && (
        <section className={card}>
          <h1 className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">{u.title}</h1>
          <p className="mt-2 text-slate-500 dark:text-slate-400">{u.sub}</p>
          {alreadyDone && bestScore !== null && (
            <p className="mt-3 rounded-2xl bg-green-50 px-4 py-3 text-sm font-bold text-green-800 dark:bg-green-950/40 dark:text-green-200">
              🎮 {lang === 'ha'
                ? `Ka riga ka gama wasan — mafi kyawun makinka ${fmt(bestScore)} (wasa). Badge ɗin Escrow Graduate naka ne.`
                : `You already finished — best score ${fmt(bestScore)} (demo). The Escrow Graduate badge is yours.`}
            </p>
          )}
          <div className="mt-4 rounded-2xl bg-amber-50 p-4 font-semibold text-slate-800 dark:bg-amber-950/40 dark:text-slate-100">
            {u.rule}
            <span className="mt-2 flex flex-wrap items-center gap-1.5">
              {u.steps.map((s, i) => (
                <span key={s} className="flex items-center gap-1.5">
                  {i > 0 && <span aria-hidden="true" className="font-extrabold text-slate-400">→</span>}
                  <span className="rounded-full border-[1.5px] border-amber-700 bg-white px-3 py-1 text-sm font-extrabold text-amber-700 dark:bg-slate-900 dark:text-amber-300">{s}</span>
                </span>
              ))}
            </span>
          </div>
          <h2 className="mt-5 text-lg font-extrabold text-slate-900 dark:text-white">{u.howTitle}</h2>
          <ol className="mt-1 list-decimal space-y-1 pl-6 text-slate-500 dark:text-slate-400">
            {u.how.map((line) => <li key={line}>{rich(line)}</li>)}
          </ol>
          <button type="button" onClick={() => start(alreadyDone)}
            className={`${btn} mt-5 min-h-14 w-full text-base`}>
            {alreadyDone ? u.replay : u.start}
          </button>
          <p className="mt-3 text-sm text-slate-500 dark:text-slate-400">{u.source}</p>
        </section>
      )}

      {phase === 'game' && (
        <>
          <div className="mb-3 grid grid-cols-3 gap-2">
            {[
              { label: u.wallet, value: fmt(run.wallet), neg: run.wallet < 0 },
              { label: u.escrow, value: fmt(run.escrow), neg: false },
            ].map((cell) => (
              <div key={cell.label} className="rounded-2xl border border-slate-200/80 bg-white px-2 py-2.5 text-center dark:border-slate-800 dark:bg-slate-900">
                <div className="text-[11px] font-bold tracking-wide text-slate-500 uppercase">{cell.label}</div>
                <div className={`mt-0.5 text-lg font-extrabold break-words ${cell.neg ? 'text-red-600 dark:text-red-400' : 'text-slate-900 dark:text-white'}`}>{cell.value}</div>
              </div>
            ))}
            <div className="rounded-2xl border border-slate-200/80 bg-white px-2 py-2.5 text-center dark:border-slate-800 dark:bg-slate-900">
              <div className="text-[11px] font-bold tracking-wide text-slate-500 uppercase">{u.trust}</div>
              <div className="mt-1.5 flex justify-center gap-1.5" aria-label={`${u.trust}: ${run.trust}/3`}>
                {[0, 1, 2].map((i) => (
                  <span key={i} aria-hidden="true" className={`h-3.5 w-3.5 rounded-full ${i < run.trust ? 'bg-green-600' : 'bg-slate-200 dark:bg-slate-700'}`} />
                ))}
              </div>
            </div>
          </div>
          <div className="mb-3 flex gap-1.5" aria-hidden="true">
            {[1, 2, 3, 4, 5, 6, 7].map((j) => (
              <span key={j} className={`h-2 flex-1 rounded-full ${j < jobNow ? 'bg-green-600' : j === jobNow ? 'bg-amber-600' : 'bg-slate-200 dark:bg-slate-700'}`} />
            ))}
          </div>

          <section className={card}>
            <div className="text-xs font-extrabold tracking-wide text-amber-700 uppercase dark:text-amber-300">{scene.stage[lang]}</div>
            <div className="mt-2 flex items-center gap-3">
              <span aria-hidden="true" className="grid h-[52px] w-[52px] shrink-0 place-items-center rounded-full bg-amber-700 text-xl font-extrabold text-white">
                {scene.client.charAt(0)}
              </span>
              <span className="min-w-0 flex-1">
                <span className="block font-extrabold text-slate-900 dark:text-white">{scene.client}</span>
                <span className="block text-sm text-slate-500 dark:text-slate-400">{scene.what[lang]}</span>
              </span>
              <span className="shrink-0 text-lg font-extrabold text-green-700 dark:text-green-300">
                {scene.cashout ? fmt(run.wallet) : fmt(scene.amount)}
              </span>
            </div>
            <p className="mt-3 rounded-2xl rounded-bl-md bg-slate-100 p-3.5 text-slate-800 dark:bg-slate-800 dark:text-slate-100">
              {fill(scene.msg[lang])}
            </p>
            <div className="mt-4 flex items-center gap-3">
              <span aria-hidden="true" className={`grid h-16 w-16 shrink-0 place-items-center rounded-full border-4 border-dashed border-white/60 bg-amber-800 text-xl font-black text-white ${run.escrow > 0 ? '' : 'opacity-45'}`}>₦</span>
              <span>
                <b className="block text-slate-900 dark:text-white">
                  {run.escrow > 0 ? `${fmt(run.escrow)} ${u.vaultLocked}` : u.vaultEmpty}
                </b>
                <span className="block text-sm text-slate-500 dark:text-slate-400">
                  {run.escrow > 0 ? u.vaultNoteLocked : u.vaultNoteEmpty}
                </span>
              </span>
            </div>

            {!feedback && (
              <>
                <h2 className="mt-5 mb-2.5 font-extrabold text-slate-900 dark:text-white">{u.choose}</h2>
                <div className="grid gap-2.5">
                  {scene.options.map((opt) => (
                    <button key={opt.text.en} type="button" onClick={() => choose(opt)}
                      className="min-h-14 w-full rounded-2xl border-2 border-slate-200 bg-white px-4 py-3 text-left font-bold text-slate-800 transition hover:border-amber-500 active:bg-amber-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100 dark:active:bg-amber-950/40">
                      {fill(opt.text[lang])}
                    </button>
                  ))}
                </div>
              </>
            )}

            {feedback && (
              <div aria-live="polite">
                <div className={`mt-4 rounded-2xl p-4 ${feedback.kind === 'good'
                  ? 'bg-green-50 dark:bg-green-950/40'
                  : feedback.kind === 'bad'
                    ? 'bg-red-50 dark:bg-red-950/40'
                    : 'bg-amber-50 dark:bg-amber-950/40'}`}>
                  <div className={`text-lg font-black ${feedback.kind === 'good'
                    ? 'text-green-700 dark:text-green-300'
                    : feedback.kind === 'bad'
                      ? 'text-red-700 dark:text-red-300'
                      : 'text-amber-800 dark:text-amber-200'}`}>
                    {feedback.kind === 'good' ? u.good : feedback.kind === 'bad' ? u.bad : u.neutral}
                  </div>
                  <p className="mt-1 text-slate-800 dark:text-slate-100">{feedback.outcome}</p>
                  {feedback.chips.length > 0 && (
                    <div className="mt-3 flex flex-wrap gap-1.5">
                      {feedback.chips.map((chip) => (
                        <span key={chip.text} className={`rounded-full border border-slate-200 bg-white px-3 py-1 text-sm font-extrabold dark:border-slate-700 dark:bg-slate-900 ${chip.cls === 'plus'
                          ? 'text-green-700 dark:text-green-300'
                          : chip.cls === 'minus'
                            ? 'text-red-700 dark:text-red-300'
                            : 'text-slate-700 dark:text-slate-200'}`}>
                          {chip.text}
                        </span>
                      ))}
                    </div>
                  )}
                  <p className="mt-2.5 font-extrabold text-slate-900 dark:text-white">{feedback.lesson}</p>
                </div>
                <button type="button" onClick={continueGame} className={`${btn} mt-4 min-h-14 w-full text-base`}>
                  {feedback.retry ? u.retry : u.cont}
                </button>
              </div>
            )}
          </section>
        </>
      )}

      {phase === 'end' && (
        <section className={card}>
          <h1 className="text-3xl font-extrabold tracking-tight text-slate-900 dark:text-white">
            {win ? u.endTitleWin : u.endTitleLose}
          </h1>
          <p className="mt-2 text-slate-500 dark:text-slate-400">{u.endSub}</p>
          <div className="mt-4 grid grid-cols-2 gap-2">
            {[
              [u.tCashed, fmt(run.cashed)],
              [u.tWallet, fmt(run.wallet)],
              [u.tCommission, fmt(run.commission)],
              [u.tLost, fmt(run.scam + run.vanished)],
              [u.tCorrect, `${run.correct} / ${run.decisions}`],
            ].map(([label, value]) => (
              <div key={label} className="rounded-2xl bg-slate-100 p-3 dark:bg-slate-800">
                <div className="text-xs font-bold text-slate-500 dark:text-slate-400">{label}</div>
                <div className="mt-0.5 text-xl font-black text-slate-900 dark:text-white">{value}</div>
              </div>
            ))}
          </div>
          {saveState === 'saving' && (
            <p className="mt-4 text-sm font-bold text-slate-500 dark:text-slate-400">
              {lang === 'ha' ? 'Ana ajiye sakamakonka…' : 'Saving your result…'}
            </p>
          )}
          {saveState === 'saved' && (
            <p className="mt-4 rounded-2xl bg-green-50 px-4 py-3 font-bold text-green-800 dark:bg-green-950/40 dark:text-green-200" role="status">
              🎮 {lang === 'ha'
                ? `Badge ɗin Escrow Graduate naka ne! Mafi kyawun makinka: ${fmt(bestScore ?? kept)} (kuɗin wasa).`
                : `Escrow Graduate badge earned! Best score: ${fmt(bestScore ?? kept)} (demo money).`}
            </p>
          )}
          {saveState === 'error' && (
            <div className="mt-4 rounded-2xl bg-red-50 px-4 py-3 dark:bg-red-950/40" role="alert">
              <p className="font-bold text-red-800 dark:text-red-200">
                {lang === 'ha' ? 'Ba a ajiye sakamakon ba tukuna.' : 'Your result is not saved yet.'}
              </p>
              <button type="button" onClick={() => void saveResult(run)} className={`${btn} mt-2 min-h-11`}>
                {lang === 'ha' ? 'Sake ajiyewa' : 'Save again'}
              </button>
            </div>
          )}
          <h2 className="mt-5 text-lg font-extrabold text-slate-900 dark:text-white">{u.lessonsTitle}</h2>
          <ul className="mt-1 list-disc space-y-1 pl-6 text-slate-700 dark:text-slate-200">
            {u.lessons.map((lesson) => <li key={lesson}>{lesson}</li>)}
          </ul>
          <button type="button" onClick={() => start(true)} className={`${btn} mt-5 min-h-14 w-full text-base`}>
            {u.replay}
          </button>
          <button type="button" onClick={onExit} className={`${btnGhost} mt-2 min-h-11 w-full`}>
            {lang === 'ha' ? 'Koma gida' : 'Back home'}
          </button>
        </section>
      )}
    </div>
  )
}
