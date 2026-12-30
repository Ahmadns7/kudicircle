import { Suspense, lazy, useEffect, useState } from 'react'
import { api, card } from './ui'

// The 3D 404 scene (and its CSS) is its own lazy chunk: it loads only
// when someone actually lands on an unknown route.
const NotFound3D = lazy(() => import('./NotFound3D').then((m) => ({ default: m.NotFound3D })))

// Public pages reachable without an account: /jobs (open jobs board)
// and the real 404 view for unknown routes. Both set their own
// document title; the server already returns the right HTTP status
// (200 for /jobs, 404 for unknown paths — no soft-404).

type PublicJob = {
  id: number; title: string; description: string; skills: string[]
  budgetKobo: number; deadline: string; createdAt: string
  client: string; username: string; avatarUrl: string; proposals: number
}

function naira(kobo: number): string {
  return '₦' + (kobo / 100).toLocaleString('en-NG', { maximumFractionDigits: 0 })
}

export function PublicJobs({ onSignup, onLogin, onHome }: {
  onSignup: () => void; onLogin: () => void; onHome: () => void
}) {
  const [jobs, setJobs] = useState<PublicJob[] | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => { document.title = 'Open jobs · KudiCircle' }, [])
  useEffect(() => {
    api<{ jobs: PublicJob[] }>('/api/public/jobs')
      .then((r) => setJobs(r.jobs))
      .catch(() => setFailed(true))
  }, [])
  return (
    <main className="min-h-dvh bg-slate-50 px-4 py-8 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="mx-auto max-w-4xl">
        <button onClick={onHome} className="inline-flex min-h-11 items-center gap-2 text-lg font-extrabold tracking-tight text-slate-900 dark:text-white">
          <span aria-hidden="true" className="grid h-8 w-8 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-sm text-white">◉</span>
          KudiCircle
        </button>
        <h1 className="mt-6 text-3xl font-extrabold text-slate-900 sm:text-4xl dark:text-white">Open jobs</h1>
        <p className="mt-2 max-w-2xl text-sm leading-relaxed text-slate-500 dark:text-slate-400">
          Freelance jobs posted on KudiCircle. Create a free account to apply —
          payment is held in live Paystack escrow until the work is delivered.
        </p>
        <div className="mt-4 flex flex-wrap gap-2">
          <button onClick={onSignup} className="min-h-11 rounded-full bg-amber-700 px-5 py-2.5 font-bold text-white transition hover:bg-amber-600 active:scale-[0.98]">Create free account</button>
          <button onClick={onLogin} className="min-h-11 rounded-full border border-slate-300 px-5 py-2.5 font-bold text-slate-800 transition hover:bg-slate-100 active:scale-[0.98] dark:border-slate-700 dark:text-white dark:hover:bg-slate-800">Sign in</button>
        </div>
        {jobs === null && !failed && (
          <p role="status" className="mt-8 text-sm font-semibold text-slate-500">Loading open jobs…</p>
        )}
        {failed && (
          <p role="alert" className="mt-8 rounded-2xl bg-red-50 px-4 py-3 text-sm font-semibold text-red-600 dark:bg-red-950">
            Could not load jobs — check your connection and reload.
          </p>
        )}
        {jobs !== null && jobs.length === 0 && (
          <div className={`${card} mt-8`}>
            <h2 className="font-extrabold text-slate-900 dark:text-white">No open jobs right now</h2>
            <p className="mt-1 text-sm text-slate-500">New jobs are posted regularly — create an account so you can apply the moment one lands.</p>
          </div>
        )}
        <ul className="mt-8 space-y-4 pb-24">
          {(jobs ?? []).map((job) => (
            <li key={job.id} className={card}>
              <div className="flex flex-wrap items-start justify-between gap-2">
                <h2 className="min-w-0 break-words text-lg font-extrabold text-slate-900 dark:text-white">{job.title}</h2>
                <p className="shrink-0 font-extrabold text-amber-700 dark:text-amber-400">{naira(job.budgetKobo)}</p>
              </div>
              <p className="mt-1 text-sm text-slate-500">
                Posted by {job.client}{job.username ? ` (@${job.username})` : ''}
                {job.deadline ? ` · deadline ${job.deadline.slice(0, 10)}` : ''}
                {` · ${job.proposals} proposal${job.proposals === 1 ? '' : 's'}`}
              </p>
              {job.description && (
                <p className="mt-2 line-clamp-3 break-words text-sm leading-relaxed">{job.description}</p>
              )}
              {job.skills.length > 0 && (
                <ul aria-label={`Skills for ${job.title}`} className="mt-3 flex flex-wrap gap-1.5">
                  {job.skills.map((skill) => (
                    <li key={skill} className="rounded-full bg-slate-100 px-2.5 py-1 text-xs font-semibold text-slate-600 dark:bg-slate-800 dark:text-slate-300">{skill}</li>
                  ))}
                </ul>
              )}
              <button onClick={onSignup} aria-label={`Create an account to apply for ${job.title}`}
                className="mt-4 min-h-11 rounded-full bg-amber-700 px-5 py-2.5 text-sm font-bold text-white transition hover:bg-amber-600 active:scale-[0.98]">
                Apply on KudiCircle
              </button>
            </li>
          ))}
        </ul>
      </div>
    </main>
  )
}

export function NotFound({ onHome, onJobs }: { onHome: () => void; onJobs: () => void }) {
  return (
    <Suspense fallback={
      <main className="grid min-h-dvh place-items-center bg-slate-50 px-4 text-center dark:bg-slate-950">
        <p role="status" className="text-sm font-semibold text-slate-500">404 — page not found…</p>
      </main>
    }>
      <NotFound3D onHome={onHome} onJobs={onJobs} />
    </Suspense>
  )
}

// Public legal pages: /privacy and /terms. English text is the exact
// wording MercuReal approved 30 Dec 2026 (18+); Hausa is its faithful
// translation. Language toggle defaults to the saved kc-language.
type LegalSection = { heading: string; body: string }
const LEGAL: Record<'privacy' | 'terms', Record<'en' | 'ha', { title: string; intro: string; sections: LegalSection[] }>> = {
  privacy: {
    en: {
      title: 'Privacy Policy',
      intro: 'KudiCircle by MercuReal Tech Solutions — Privacy Policy. Last updated 30 December 2026.',
      sections: [
        { heading: 'What we collect.', body: 'Account details you give us (name, username, email, photo, profile fields); content you post (posts, messages, services, jobs, files); activity needed to run the service (logins, security logs, notifications); and, if you cash out, the payout bank details you enter on the Wallet → Cash out screen.' },
        { heading: 'Sign-in providers.', body: 'If you sign in with Google or GitHub, we receive only your name, email address (where the provider shares it), profile photo and a provider user ID, and we use them only to create and secure your KudiCircle account. We do not sell personal data, and we do not use Google user data for advertising.' },
        { heading: 'Money.', body: 'Deposits, contract escrow and cash-outs are real naira processed through Paystack. Card details are entered only on Paystack checkout — KudiCircle does not collect or store card details. We keep transaction records (amount, fee, status, reference) to operate your wallet, escrow and cash-outs and to resolve disputes.' },
        { heading: 'How we use data.', body: 'To operate accounts, messaging, jobs, wallet and escrow; to prevent abuse and fraud; to send account emails you request (verification, password reset) via our email provider; and to understand aggregate usage through privacy-respecting analytics. Optional features you choose to use — Telegram linking, automated support (Ask Kudi) and tap-to-translate — process only the content needed for that feature.' },
        { heading: 'Optional verification.', body: 'Verification tiers (email, phone, NIN identity, business/CAC) are optional and never required for basic use. Phone, NIN and CAC provider checks are not switched on yet, so KudiCircle does not collect those details today. If a licensed provider is connected later, we will ask your consent first, send only the details needed for that check, and store only the result, provider reference, a secure hash (to flag duplicates for admin review) and the last 4 digits — never the full NIN, phone or registration number. Business documents you submit for admin review are stored privately and shown only to admins.' },
        { heading: 'Your controls.', body: 'Profile privacy settings, block/mute, connected-account unlinking, data export and account deactivation in Settings. Deactivation hides your profile and stops sign-in until you return. Contact sadiqahmadnasir7@gmail.com for access or deletion requests.' },
        { heading: 'Security.', body: 'Passwords are hashed, sessions are protected, and sensitive actions require re-authentication. No system is perfectly secure; report issues to the contact email above.' },
      ],
    },
    ha: {
      title: 'Manufar Sirri (Privacy Policy)',
      intro: 'KudiCircle na MercuReal Tech Solutions — Manufar Sirri. An sabunta 30 Disamba 2026.',
      sections: [
        { heading: 'Abin da muke tattarawa.', body: 'Bayanan asusu da ka ba mu (suna, username, email, hoto, bayanan profile); abin da ka wallafa (posts, saƙonni, services, jobs, files); ayyukan da ake buƙata don gudanar da sabis ɗin (shiga, security logs, notifications); kuma idan ka cire kuɗi, bayanan bankin biya da ka shigar a Wallet → Cash out.' },
        { heading: 'Masu ba da shiga.', body: 'Idan ka shiga da Google ko GitHub, muna karɓar sunanka, email ɗinka (inda mai ba da sabis ya raba), hoton profile da provider user ID kawai, kuma muna amfani da su ne kawai don ƙirƙira da kare asusunka na KudiCircle. Ba mu sayar da bayanan sirri, kuma ba mu amfani da bayanan Google don talla.' },
        { heading: 'Kuɗi.', body: 'Saka kuɗi, escrow na kwangila da cire kuɗi naira na gaske ne ta Paystack. Ana shigar da bayanan kati a Paystack checkout kawai — KudiCircle ba ya tattara ko adana bayanan kati. Muna adana bayanan ma\'amala (adadi, kuɗin sabis, matsayi, reference) don gudanar da walat, escrow da cire kuɗinka da warware rigima.' },
        { heading: 'Yadda muke amfani da bayanai.', body: 'Don gudanar da asusu, saƙonni, jobs, walat da escrow; don hana cin zarafi da damfara; don aika email ɗin asusu da ka nema (tabbatarwa, sake saita password) ta mai ba mu email; da fahimtar amfani gaba ɗaya ta analytics mai mutunta sirri. Abubuwan zaɓi da ka zaɓa amfani da su — haɗa Telegram, tallafin atomatik (Ask Kudi) da tap-to-translate — suna sarrafa abin da ake buƙata don wannan aikin kawai.' },
        { heading: 'Tabbatarwa na zaɓi.', body: 'Matakan tabbatarwa (email, waya, NIN, kasuwanci/CAC) zaɓi ne, ba a buƙatar su don amfani na asali. Binciken waya, NIN da CAC ta provider bai kunna ba tukuna, don haka KudiCircle ba ya tattara waɗannan bayanai a yau. Idan an haɗa provider mai lasisi daga baya, za mu nemi izinka da farko, mu aika bayanan da ake buƙata don wannan binciken kawai, mu adana sakamako, provider reference, hash mai tsaro (don nuna kwafi ga admin ya duba) da lambobi 4 na ƙarshe kawai — ba cikakken NIN, waya ko lambar rajista ba. Takardun kasuwanci da ka aika don admin ya duba ana adana su a sirri, admin kawai ke gani.' },
        { heading: 'Ikonka.', body: 'Saitunan sirrin profile, block/mute, cire haɗin asusun da aka haɗa, fitar da bayanai da kashe asusu a Settings. Kashe asusu na ɓoye profile ɗinka ya dakatar da shiga har ka dawo. Tuntuɓi sadiqahmadnasir7@gmail.com don buƙatar samun bayanai ko gogewa.' },
        { heading: 'Tsaro.', body: 'Ana hashed passwords, ana kare sessions, kuma ayyuka masu muhimmanci na buƙatar sake tabbatar da kai. Babu tsarin da ya cika tsaro; ka ba da rahoton matsala zuwa email ɗin da ke sama.' },
      ],
    },
  },
  terms: {
    en: {
      title: 'Terms of Use',
      intro: 'KudiCircle by MercuReal Tech Solutions — Terms of Use. Last updated 30 December 2026.',
      sections: [
        { heading: '', body: "KudiCircle is a social and freelancing platform operated by MercuReal Tech Solutions, Kano, Nigeria. By using it you agree to: provide accurate account information; be at least 18 years old, or use KudiCircle only with a parent/guardian's consent; not impersonate others; not post unlawful, abusive or fraudulent content; and not attempt to bypass security or abuse other users." },
        { heading: 'Money is live.', body: "Wallet, escrow and cash-out features use real naira through Paystack. Current fees, always shown before you confirm: deposit fee 1% (minimum deposit ₦100); cash-out flat fee ₦100 (minimum ₦500, verified email, admin approval required); contract escrow commission 5% from the freelancer's share on release. Fees may change; the fee shown at confirmation is the fee that applies. Keep contract scope, files and payment inside KudiCircle — payments made outside escrow are not protected by KudiCircle." },
        { heading: 'Disputes.', body: 'If a contract goes wrong, either side may open a dispute; escrow stays frozen while an admin reviews both sides and releases, refunds or splits it with a written reason. There is no automatic escrow release.' },
        { heading: '', body: 'We may suspend or remove accounts that break these terms. The service is provided as-is; features may change. These terms are governed by the laws of Nigeria. Contact: sadiqahmadnasir7@gmail.com.' },
      ],
    },
    ha: {
      title: 'Sharuɗɗan Amfani (Terms of Use)',
      intro: 'KudiCircle na MercuReal Tech Solutions — Sharuɗɗan Amfani. An sabunta 30 Disamba 2026.',
      sections: [
        { heading: '', body: 'KudiCircle dandalin sada zumunta da aikin freelance ne da MercuReal Tech Solutions, Kano, Najeriya ke gudanarwa. Ta amfani da shi ka yarda: ka ba da bayanan asusu daidai; ka kai shekara 18, ko ka yi amfani da KudiCircle da izinin iyaye/mai kula kawai; ba za ka yi kwaikwayon wasu ba; ba za ka wallafa abin da ya saɓa doka, cin zarafi ko damfara ba; kuma ba za ka yi ƙoƙarin ketare tsaro ko cin zarafin wasu masu amfani ba.' },
        { heading: 'Kuɗi na gaske ne.', body: 'Walat, escrow da cire kuɗi naira na gaske ne ta Paystack. Kuɗin sabis na yanzu, ana nuna su kafin ka tabbatar: saka kuɗi 1% (ƙaramar saka ₦100); cire kuɗi ₦100 a tsaye (ƙarami ₦500, email da aka tabbatar, amincewar admin ake buƙata); kwamishan escrow na kwangila 5% daga rabon freelancer lokacin saki. Kuɗin sabis na iya canzawa; kuɗin da aka nuna lokacin tabbatarwa shi ne mai aiki. Ka riƙe iyakar kwangila, files da biya a cikin KudiCircle — biyan da aka yi wajen escrow KudiCircle ba ya kare shi.' },
        { heading: 'Rigima.', body: 'Idan kwangila ta lalace, kowane ɓangare na iya buɗe rigima; escrow na daskarewa yayin da admin ke duba ɓangarorin biyu ya saki, ya dawo ko ya raba shi da dalili a rubuce. Babu sakin escrow ta atomatik.' },
        { heading: '', body: 'Za mu iya dakatar ko cire asusun da ya karya waɗannan sharuɗɗa. Ana ba da sabis ɗin kamar yadda yake; abubuwa na iya canzawa. Dokokin Najeriya ne ke mulkin waɗannan sharuɗɗa. Tuntuɓa: sadiqahmadnasir7@gmail.com.' },
      ],
    },
  },
}

export function LegalPage({ kind, onHome }: { kind: 'privacy' | 'terms'; onHome: () => void }) {
  const [lang, setLang] = useState<'en' | 'ha'>(() => {
    try { return localStorage.getItem('kc-language') === 'ha' ? 'ha' : 'en' } catch { return 'en' }
  })
  const doc = LEGAL[kind][lang]
  useEffect(() => { document.title = `${doc.title} · KudiCircle` }, [doc.title])
  const other = kind === 'privacy' ? '/terms' : '/privacy'
  return (
    <main className="min-h-dvh bg-slate-50 px-4 py-8 text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="mx-auto max-w-3xl">
        <button onClick={onHome} className="inline-flex min-h-11 items-center gap-2 text-lg font-extrabold tracking-tight text-slate-900 dark:text-white">
          <span aria-hidden="true" className="grid h-8 w-8 place-items-center rounded-full bg-gradient-to-br from-amber-400 to-orange-600 text-sm text-white">◉</span>
          KudiCircle
        </button>
        <div className="mt-4 flex flex-wrap gap-2" role="group" aria-label="Language / Harshe">
          {(['en', 'ha'] as const).map((l) => (
            <button key={l} onClick={() => setLang(l)} aria-pressed={lang === l}
              className={`min-h-11 rounded-full px-5 py-2.5 font-bold transition active:scale-[0.98] ${lang === l ? 'bg-amber-700 text-white' : 'border border-slate-300 text-slate-800 hover:bg-slate-100 dark:border-slate-700 dark:text-white dark:hover:bg-slate-800'}`}>
              {l === 'en' ? 'English' : 'Hausa'}
            </button>
          ))}
        </div>
        <h1 className="mt-6 text-3xl font-extrabold text-slate-900 sm:text-4xl dark:text-white">{doc.title}</h1>
        <p className="mt-2 text-sm leading-relaxed text-slate-500 dark:text-slate-400">{doc.intro}</p>
        <div className="mt-6 space-y-5 pb-16">
          {doc.sections.map((s, i) => (
            <p key={i} className="text-base leading-relaxed">
              {s.heading && <strong className="text-slate-900 dark:text-white">{s.heading} </strong>}
              {s.body}
            </p>
          ))}
          <p className="flex flex-wrap gap-x-5 text-sm font-bold">
            <a href={other} className="inline-flex min-h-11 items-center text-amber-700 hover:underline dark:text-amber-400">
              {kind === 'privacy' ? (lang === 'ha' ? 'Sharuɗɗan Amfani' : 'Terms of Use') : (lang === 'ha' ? 'Manufar Sirri' : 'Privacy Policy')}
            </a>
            <a href="/" className="inline-flex min-h-11 items-center text-amber-700 hover:underline dark:text-amber-400">
              {lang === 'ha' ? 'Gida' : 'Home'}
            </a>
          </p>
        </div>
      </div>
    </main>
  )
}
