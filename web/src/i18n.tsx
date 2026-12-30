import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import { api } from './ui'

// Item 11: Hausa / English toggle for key UI strings (nav, auth,
// onboarding, jobs, wallet headings/buttons, settings extras).
// English is the fallback for any missing key. Choice persists in
// localStorage immediately and, when signed in, in the user
// preference (PUT /api/me/language); on sign-in the server preference
// wins (syncLanguageFromServer, called from App).

export type Language = 'en' | 'ha'

const STORAGE_KEY = 'kc-language'

const en = {
  // nav
  'nav.feed': 'Feed', 'nav.messages': 'Messages', 'nav.chats': 'Chats', 'nav.jobs': 'Jobs', 'nav.people': 'People', 'nav.groups': 'Groups', 'nav.saved': 'Saved',
  'nav.events': 'Events', 'nav.marketplace': 'Marketplace',
  'nav.freelance': 'Freelance', 'nav.wallet': 'Wallet',
  'nav.discover': 'Discover', 'nav.work': 'Work', 'nav.social': 'Social',
  'nav.security': 'Security', 'nav.settings': 'Settings',
  'nav.myProfile': 'My profile', 'nav.profile': 'Profile',
  'nav.admin': 'Admin', 'nav.more': 'More', 'nav.market': 'Market',
  'nav.verify': 'Verify', 'nav.verifyTransaction': 'Verify transaction',
  'nav.signOut': 'Sign out', 'nav.notifications': 'Notifications',
  'nav.searchPlaceholder': 'Search people & posts…',
  'nav.search': 'Search', 'nav.clearSearch': 'Clear search',
  'nav.closeNotifications': 'Close notifications',
  'nav.nothingYet': 'Nothing yet.',
  // language
  'lang.language': 'Language', 'lang.english': 'English', 'lang.hausa': 'Hausa',
  'lang.choose': 'Choose your language',
  // auth
  'auth.loginHeading': 'Sign in', 'auth.signupHeading': 'Create account',
  'auth.forgotHeading': 'Reset your password', 'auth.resetHeading': 'Set a new password',
  'auth.welcomeBack': 'Welcome back — sign in with your email or username.',
  'auth.createIntro': 'Create your account — feed, groups, freelance work, and private messaging.',
  'auth.forgotIntro': 'Enter your email or username and we will email you a reset link (expires in 1 hour). Signed up with Google/GitHub and have no password yet? This also sets your first password.',
  'auth.resetIntro': 'Choose a new password for your account.',
  'auth.yourName': 'Your name', 'auth.username': 'Username',
  'auth.email': 'Email', 'auth.emailOrUsername': 'Email or username',
  'auth.password': 'Password', 'auth.newPassword': 'New password',
  'auth.confirmPassword': 'Confirm password',
  'auth.rememberMe': 'Remember me on this device (30 days)',
  'auth.signIn': 'Sign in', 'auth.createAccount': 'Create account',
  'auth.forgotPassword': 'Forgot your password?',
  'auth.newHere': 'New here? Create an account',
  'auth.alreadyHave': 'Already have an account? Sign in',
  'auth.backToSignIn': 'Back to sign in',
  'auth.pleaseWait': 'Please wait…',
  'auth.createResetLink': 'Create reset link',
  'auth.setNewPassword': 'Set new password',
  'auth.show': 'Show', 'auth.hide': 'Hide',
  'auth.passwordHint': 'At least 8 characters with a letter and a number.',
  // onboarding
  'onb.gettingStarted': '🚀 Getting started on KudiCircle',
  'onb.allSet': '🎉 You are all set!',
  'onb.allSetHint': 'Profile, service and first application done — now go win work.',
  'onb.doneOf': 'done — finish these to start earning.',
  'onb.of': 'of',
  'onb.start': 'Start', 'onb.browseJobs': 'Browse jobs',
  'onb.resendEmail': 'Resend email', 'onb.sending': 'Sending…',
  'onb.hideChecklist': 'Hide this checklist',
  'onb.step.verify_email': 'Verify email — unlock jobs, services & cash-out (1 min)',
  'onb.step.freelancer_profile': 'Add headline + skills — so clients can find you (2 min)',
  'onb.step.list_service': 'List first service or apply to a job — your first escrow starts here',
  'onb.step.apply_job': 'Apply for your first job',
  'onb.step.set_password': 'Set a password',
  'onb.step.follow_channel': 'Follow @KudiCircleJobs on Telegram (optional)',
  'onb.step.escrow_game': '🎮 Play the escrow game — learn escrow with demo money (optional, 2 min)',
  'onb.playGame': 'Play game',
  'onb.setPassword': 'Set password', 'onb.skip': 'Skip', 'onb.skipForNow': 'Skip for now',
  'onb.newPassword': 'New password', 'onb.confirmPassword': 'Confirm password',
  'onb.saving': 'Saving…',
  'onb.profile.title': 'Complete your profile (optional)',
  'onb.profile.hint': 'Only steps you have not finished. Skip any step or hide this card — nothing is blocked.',
  'onb.profile.step.profile_photo': 'Add a profile photo',
  'onb.profile.step.profile_bio': 'Add a short bio',
  'onb.profile.step.profile_headline': 'Add your headline',
  'onb.profile.step.profile_skills': 'Add your skills',
  'onb.profile.step.profile_location': 'Add your location',
  'onb.profile.step.post_first_job': 'Post your first job',
  'onb.profile.postJob': 'Post a job',
  // jobs / freelance
  'jobs.freelancers': 'Freelancers', 'jobs.services': 'Services',
  'jobs.jobs': 'Jobs', 'jobs.contests': '🏆 Contests', 'jobs.offers': 'Offers',
  'jobs.myContracts': 'My contracts', 'jobs.alertsAnalytics': 'Alerts & analytics',
  'jobs.myProfile': 'My freelance profile',
  'jobs.postJob': 'Post a job', 'jobs.jobTitle': 'Job title',
  'jobs.describeWork': 'Describe the work…',
  'jobs.skills': 'Skills (comma separated)',
  'jobs.budget': 'Budget (₦)', 'jobs.postJobBtn': 'Post job',
  'jobs.myJobs': 'My jobs', 'jobs.openJobs': 'Open jobs',
  'jobs.searchJobs': 'Search jobs…', 'jobs.noOpenJobs': 'No open jobs.',
  'jobs.apply': 'Apply', 'jobs.viewProposals': 'View proposals',
  'jobs.yourProposal': 'Your proposal', 'jobs.opening': 'Opening…',
  'jobs.saveSearch': '🔔 Save this search & alert me',
  'jobs.savedSearches': 'Saved searches & job alerts',
  'jobs.savedSearchHint': 'We notify you when a new job matches. Pause or delete any time.',
  'jobs.noSavedSearches': 'No saved searches yet — search above and save it to get job alerts.',
  'jobs.alertsOn': 'Alerts on', 'jobs.alertsPaused': 'Paused',
  'jobs.pause': 'Pause', 'jobs.resume': 'Resume', 'jobs.delete': 'Delete',
  'jobs.previewMatches': 'Preview matches', 'jobs.hideMatches': 'Hide matches',
  'jobs.noMatches': 'No open jobs match right now.',
  'jobs.anyKeyword': 'Any keyword', 'jobs.anySkill': 'any skill',
  'jobs.matchesSoFar': 'matches so far', 'jobs.lastMatch': 'last match',
  'jobs.minBudget': 'Min budget (₦, optional)',
  'jobs.maxBudget': 'Max budget (₦, optional)',
  'jobs.searchSaved': 'Search saved — we will alert you about matching jobs.',
  // wallet
  'wallet.wallet': 'Wallet', 'wallet.loading': 'Loading wallet…',
  'wallet.available': 'Available',
  'wallet.heldEscrow': 'Held in escrow (you funded)',
  'wallet.pendingCashouts': 'Pending cash-outs',
  'wallet.addTestMoney': 'Add money',
  'wallet.cashOut': 'Cash out ',
  'wallet.requestCashOut': 'Request cash-out',
  'wallet.history': 'History', 'wallet.cancel': 'Cancel',
  'wallet.deposit': 'Deposit', 'wallet.cashOutShort': 'Cash out',
  'wallet.amount': 'Amount (₦)', 'wallet.newer': '← Newer',
  'wallet.older': 'Older →', 'wallet.noTransactions': 'No transactions yet.',
  // settings extras (items 9/10/11)
  'set.emailDigest': 'Email digest',
  'set.digestHint': 'A summary of your notifications and matching jobs by email. Off by default; every email has an unsubscribe link.',
  'set.digestOff': 'Off', 'set.digestDaily': 'Daily', 'set.digestWeekly': 'Weekly',
  'set.digestSendNow': 'Send me one now',
  'set.digestNoSmtp': 'Email is not configured on the server yet (SMTP), so digests cannot be sent.',
  'set.digestVerifyFirst': 'Verify your email address first — digests only go to verified addresses.',
  'set.loginAlerts': 'Login alerts',
  'set.loginAlertsHint': 'Get an in-app, push and email alert when your account signs in.',
  'set.loginAlertsOn': 'Login alerts on',
  'set.loginAlertsNewOnly': 'Only for a new device or location',
  'set.saved': 'Saved',
  // 404 page
  'nf.title': 'Page not found',
  'nf.heading': 'This page got lost in the circle!',
  'nf.body': 'The link may be old or mistyped — this page does not exist on KudiCircle. Your money, jobs and messages are safe; head back below.',
  'nf.hint': 'Drag to tilt the scene · tap the ₦ coins to collect them · tap the 0 to flip it',
  'nf.coins': 'Coins collected:',
  'nf.allCoins': '🎉 You found them all! Now head home and put them to work.',
  'nf.coinTap': 'Collect this coin',
  'nf.coinGot': 'Coin collected',
  'nf.flip': 'Flip the zero coin',
  'nf.home': 'KudiCircle home',
  'nf.jobs': 'Browse open jobs',
  'nf.verify': 'Verify a transaction',
} as const

export type I18nKey = keyof typeof en

const ha: Partial<Record<I18nKey, string>> = {
  'nav.feed': 'Labarai', 'nav.messages': 'Saƙonni', 'nav.chats': 'Hira', 'nav.jobs': 'Ayyuka', 'nav.people': 'Mutane', 'nav.groups': 'Ƙungiyoyi', 'nav.saved': 'An Ajiye',
  'nav.events': 'Taro', 'nav.marketplace': 'Kasuwa',
  'nav.freelance': 'Aiki mai zaman kansa', 'nav.wallet': 'Jakar kuɗi',
  'nav.discover': 'Gano', 'nav.work': 'Aiki', 'nav.social': 'Zamantakewa',
  'nav.security': 'Tsaro', 'nav.settings': 'Saituna',
  'nav.myProfile': 'Bayani na', 'nav.profile': 'Bayani na',
  'nav.admin': 'Mai gudanarwa', 'nav.more': 'Ƙari', 'nav.market': 'Kasuwa',
  'nav.verify': 'Tabbatar', 'nav.verifyTransaction': 'Tabbatar da mu’amala',
  'nav.signOut': 'Fita', 'nav.notifications': 'Sanarwa',
  'nav.searchPlaceholder': 'Nemi mutane da sakonni…',
  'nav.search': 'Nema', 'nav.clearSearch': 'Goge nema',
  'nav.closeNotifications': 'Rufe sanarwa',
  'nav.nothingYet': 'Babu komai tukuna.',
  'lang.language': 'Harshe', 'lang.english': 'Turanci', 'lang.hausa': 'Hausa',
  'lang.choose': 'Zaɓi harshenka',
  'auth.loginHeading': 'Shiga', 'auth.signupHeading': 'Ƙirƙiri asusu',
  'auth.forgotHeading': 'Sake saita kalmar sirri', 'auth.resetHeading': 'Saita sabuwar kalmar sirri',
  'auth.welcomeBack': 'Barka da dawowa — shiga da imel ko sunan mai amfani.',
  'auth.createIntro': 'Ƙirƙiri asusunka — labarai, ƙungiyoyi, aiki mai zaman kansa, da saƙon sirri.',
  'auth.forgotIntro': 'Shigar da imel ko sunan mai amfani, za mu aiko maka hanyar sake saiti ta imel (tana ƙarewa cikin awa 1). Ka shiga da Google/GitHub ba ka da kalmar sirri tukuna? Wannan ma zai saita maka ta farko.',
  'auth.resetIntro': 'Zaɓi sabuwar kalmar sirri don asusunka.',
  'auth.yourName': 'Sunanka', 'auth.username': 'Sunan mai amfani',
  'auth.email': 'Imel', 'auth.emailOrUsername': 'Imel ko sunan mai amfani',
  'auth.password': 'Kalmar sirri', 'auth.newPassword': 'Sabuwar kalmar sirri',
  'auth.confirmPassword': 'Tabbatar da kalmar sirri',
  'auth.rememberMe': 'Ka tuna da ni a wannan na’ura (kwana 30)',
  'auth.signIn': 'Shiga', 'auth.createAccount': 'Ƙirƙiri asusu',
  'auth.forgotPassword': 'Ka manta kalmar sirri?',
  'auth.newHere': 'Sabon ka nan? Ƙirƙiri asusu',
  'auth.alreadyHave': 'Kana da asusu? Shiga',
  'auth.backToSignIn': 'Koma shiga',
  'auth.pleaseWait': 'Da fatan za a jira…',
  'auth.createResetLink': 'Ƙirƙiri hanyar sake saiti',
  'auth.setNewPassword': 'Saita sabuwar kalmar sirri',
  'auth.show': 'Nuna', 'auth.hide': 'Ɓoye',
  'auth.passwordHint': 'Aƙalla haruffa 8 tare da harafi da lamba.',
  'onb.gettingStarted': '🚀 Fara amfani da KudiCircle',
  'onb.allSet': '🎉 Ka gama shiri!',
  'onb.allSetHint': 'Bayani, hidima da nema na farko sun gama — yanzu je ka nemi aiki.',
  'onb.doneOf': 'sun gama — kammala waɗannan don fara samun kuɗi.',
  'onb.of': 'cikin',
  'onb.start': 'Fara', 'onb.browseJobs': 'Duba ayyuka',
  'onb.resendEmail': 'Sake aika imel', 'onb.sending': 'Ana aikawa…',
  'onb.hideChecklist': 'Ɓoye wannan jerin',
  'onb.step.verify_email': 'Tabbatar da imel — buɗe ayyuka, hidima da fitar kuɗi (minti 1)',
  'onb.step.freelancer_profile': 'Ƙara taken aiki + ƙwarewa — domin abokan ciniki su same ka (minti 2)',
  'onb.step.list_service': 'Jera hidimarka ta farko ko nemi aiki — escrow ɗinka na farko zai fara a nan',
  'onb.step.apply_job': 'Nemi aikinka na farko',
  'onb.step.set_password': 'Saita kalmar sirri',
  'onb.step.follow_channel': 'Bi @KudiCircleJobs a Telegram (zaɓi ne)',
  'onb.step.escrow_game': '🎮 Yi wasan escrow — koyi escrow da kuɗin wasa (zaɓi ne, minti 2)',
  'onb.playGame': 'Fara wasa',
  'onb.setPassword': 'Saita kalmar sirri', 'onb.skip': 'Tsallake', 'onb.skipForNow': 'Tsallake yanzu',
  'onb.newPassword': 'Sabuwar kalmar sirri', 'onb.confirmPassword': 'Tabbatar da kalmar sirri',
  'onb.saving': 'Ana ajiyewa…',
  'onb.profile.title': 'Cika bayananka (zaɓi ne)',
  'onb.profile.hint': 'Matakan da ba ka gama ba kaɗai. Tsallake kowane mataki ko ɓoye wannan kati — babu abin da aka toshe.',
  'onb.profile.step.profile_photo': 'Ƙara hoton bayani',
  'onb.profile.step.profile_bio': 'Ƙara gajeren bayani game da kai',
  'onb.profile.step.profile_headline': 'Ƙara taken aikinka',
  'onb.profile.step.profile_skills': 'Ƙara ƙwarewarka',
  'onb.profile.step.profile_location': 'Ƙara wurinka',
  'onb.profile.step.post_first_job': 'Sanya aikinka na farko',
  'onb.profile.postJob': 'Sanya aiki',
  'jobs.freelancers': 'Masu aiki', 'jobs.services': 'Hidimomi',
  'jobs.jobs': 'Ayyuka', 'jobs.contests': '🏆 Gasanni', 'jobs.offers': 'Tayin aiki',
  'jobs.myContracts': 'Kwangilolina', 'jobs.alertsAnalytics': 'Sanarwa da ƙididdiga',
  'jobs.myProfile': 'Bayanan aikin kaina',
  'jobs.postJob': 'Sanya aiki', 'jobs.jobTitle': 'Taken aiki',
  'jobs.describeWork': 'Bayyana aikin…',
  'jobs.skills': 'Ƙwarewa (rabu da waƙafi)',
  'jobs.budget': 'Kasafin kuɗi (₦)', 'jobs.postJobBtn': 'Sanya aiki',
  'jobs.myJobs': 'Ayyukana', 'jobs.openJobs': 'Ayyukan da ke buɗe',
  'jobs.searchJobs': 'Nemi ayyuka…', 'jobs.noOpenJobs': 'Babu ayyukan da ke buɗe.',
  'jobs.apply': 'Nema', 'jobs.viewProposals': 'Duba shawarwari',
  'jobs.yourProposal': 'Shawararka', 'jobs.opening': 'Ana buɗewa…',
  'jobs.saveSearch': '🔔 Ajiye wannan bincike, ka sanar da ni',
  'jobs.savedSearches': 'Binciken da aka ajiye da sanarwar aiki',
  'jobs.savedSearchHint': 'Za mu sanar da kai idan sabon aiki ya dace. Ka dakatar ko ka goge a kowane lokaci.',
  'jobs.noSavedSearches': 'Babu binciken da aka ajiye tukuna — yi bincike a sama ka ajiye shi don samun sanarwar aiki.',
  'jobs.alertsOn': 'Sanarwa a kunne', 'jobs.alertsPaused': 'An dakatar',
  'jobs.pause': 'Dakatar', 'jobs.resume': 'Ci gaba', 'jobs.delete': 'Goge',
  'jobs.previewMatches': 'Duba ayyukan da suka dace', 'jobs.hideMatches': 'Ɓoye',
  'jobs.noMatches': 'Babu ayyukan da suka dace a yanzu.',
  'jobs.anyKeyword': 'Kowane kalma', 'jobs.anySkill': 'kowane ƙwarewa',
  'jobs.matchesSoFar': 'ayyukan da suka dace zuwa yanzu', 'jobs.lastMatch': 'na ƙarshe',
  'jobs.minBudget': 'Ƙaramin kasafin kuɗi (₦, ba dole ba)',
  'jobs.maxBudget': 'Babban kasafin kuɗi (₦, ba dole ba)',
  'jobs.searchSaved': 'An ajiye bincike — za mu sanar da kai game da ayyukan da suka dace.',
  'wallet.wallet': 'Jakar kuɗi', 'wallet.loading': 'Ana ɗaukar jakar kuɗi…',
  'wallet.available': 'Akwai',
  'wallet.heldEscrow': 'An riƙe a escrow (kaine ka saka)',
  'wallet.pendingCashouts': 'Cire kuɗi da ke jira',
  'wallet.addTestMoney': 'Ƙara kuɗi',
  'wallet.cashOut': 'Cire kuɗi',
  'wallet.requestCashOut': 'Nemi cire kuɗi',
  'wallet.history': 'Tarihi', 'wallet.cancel': 'Soke',
  'wallet.deposit': 'Ƙara kuɗi', 'wallet.cashOutShort': 'Cire kuɗi',
  'wallet.amount': 'Adadi (₦)', 'wallet.newer': '← Sababbi',
  'wallet.older': 'Tsofaffi →', 'wallet.noTransactions': 'Babu mu’amala tukuna.',
  'set.emailDigest': 'Taƙaitaccen imel',
  'set.digestHint': 'Taƙaitaccen bayanin sanarwarka da ayyukan da suka dace ta imel. A kashe yake tun farko; kowane imel yana da hanyar cirewa.',
  'set.digestOff': 'Kashe', 'set.digestDaily': 'Kullum', 'set.digestWeekly': 'Mako-mako',
  'set.digestSendNow': 'Aika min ɗaya yanzu',
  'set.digestNoSmtp': 'Ba a saita imel a uwar garken ba tukuna (SMTP), don haka ba za a iya aika taƙaitaccen bayani ba.',
  'set.digestVerifyFirst': 'Tabbatar da adireshin imel ɗinka tukuna — taƙaitaccen bayani yana zuwa adireshin da aka tabbatar ne kawai.',
  'set.loginAlerts': 'Sanarwar shiga',
  'set.loginAlertsHint': 'Samu sanarwa a ciki, push da imel idan an shiga asusunka.',
  'set.loginAlertsOn': 'Sanarwar shiga a kunne',
  'set.loginAlertsNewOnly': 'Sai idan sabuwar na’ura ce ko sabon wuri',
  'set.saved': 'An ajiye',
  'nf.title': 'Ba a sami shafin ba',
  'nf.heading': 'Wannan shafin ya ɓace a cikin da’ira!',
  'nf.body': 'Wataƙila hanyar ta tsufa ko an yi kuskuren rubutu — wannan shafin babu shi a KudiCircle. Kuɗinka, ayyukanka da saƙonninka suna cikin aminci; koma ƙasa.',
  'nf.hint': 'Ja don karkatar da wurin · taɓa tsabar ₦ don tattara su · taɓa 0 don juya ta',
  'nf.coins': 'Tsabar da aka tattara:',
  'nf.allCoins': '🎉 Ka same su duka! Yanzu koma gida ka sa su aiki.',
  'nf.coinTap': 'Tattara wannan tsabar',
  'nf.coinGot': 'An tattara tsabar',
  'nf.flip': 'Juya tsabar sifili',
  'nf.home': 'Gidan KudiCircle',
  'nf.jobs': 'Duba ayyukan da ke buɗe',
  'nf.verify': 'Tabbatar da mu’amala',
}

type I18n = {
  lang: Language
  setLang: (lang: Language) => void
  t: (key: I18nKey) => string
}

const I18nContext = createContext<I18n>({
  lang: 'en',
  setLang: () => {},
  t: (key) => en[key] ?? key,
})

function storedLanguage(): Language {
  try {
    return window.localStorage.getItem(STORAGE_KEY) === 'ha' ? 'ha' : 'en'
  } catch {
    return 'en'
  }
}

export function LanguageProvider({ children }: { children: ReactNode }) {
  const [lang, setLangState] = useState<Language>(storedLanguage)

  const apply = useCallback((next: Language) => {
    setLangState(next)
    try { window.localStorage.setItem(STORAGE_KEY, next) } catch { /* private mode */ }
    document.documentElement.lang = next === 'ha' ? 'ha' : 'en'
  }, [])

  useEffect(() => { document.documentElement.lang = lang === 'ha' ? 'ha' : 'en' }, [lang])

  const setLang = useCallback((next: Language) => {
    apply(next)
    // Persist to the account when signed in; a 401 (signed out) just
    // leaves the localStorage choice in place.
    api('/api/me/language', { method: 'PUT', body: JSON.stringify({ language: next }) })
      .catch(() => {})
  }, [apply])

  const t = useCallback(
    (key: I18nKey) => (lang === 'ha' ? ha[key] ?? en[key] : en[key]) ?? key,
    [lang],
  )

  // Expose apply for syncLanguageFromServer without a prop drill.
  useEffect(() => {
    ;(window as unknown as { __kcApplyLanguage?: (l: Language) => void }).__kcApplyLanguage = apply
  }, [apply])

  return <I18nContext.Provider value={{ lang, setLang, t }}>{children}</I18nContext.Provider>
}

export function useI18n(): I18n {
  return useContext(I18nContext)
}

/** After sign-in: the account preference wins over this device. */
export async function syncLanguageFromServer(): Promise<void> {
  try {
    const d = await api<{ language: string }>('/api/me/language')
    if (d.language === 'ha' || d.language === 'en') {
      const apply = (window as unknown as { __kcApplyLanguage?: (l: Language) => void }).__kcApplyLanguage
      apply?.(d.language)
    }
  } catch { /* signed out or offline: keep local choice */ }
}

/** EN | Hausa segmented toggle (header, auth, settings). */
export function LanguageToggle({ compact = false }: { compact?: boolean }) {
  const { lang, setLang, t } = useI18n()
  const seg = (active: boolean) =>
    `min-h-11 rounded-full ${compact ? 'px-2.5' : 'px-4'} py-1.5 text-sm font-bold transition ${
      active ? 'bg-amber-700 text-white' : 'text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800'}`
  return (
    <div role="group" aria-label={t('lang.choose')}
      className="inline-flex items-center gap-1 rounded-full border border-slate-300 p-0.5 dark:border-slate-700">
      <button type="button" aria-pressed={lang === 'en'} onClick={() => setLang('en')} className={seg(lang === 'en')}>
        EN
      </button>
      <button type="button" aria-pressed={lang === 'ha'} onClick={() => setLang('ha')} className={seg(lang === 'ha')}>
        Hausa
      </button>
    </div>
  )
}
