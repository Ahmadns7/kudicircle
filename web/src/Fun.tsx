import { useCallback, useEffect, useRef, useState } from 'react'
import { api, btn, btnGhost, card, chip, navigateTo, openProfile, toast, ViewSkeleton } from './ui'
import { useI18n } from './i18n'

// Fun hub: daily check-in streak, daily quiz, Daily Bonus Wheel,
// weekly challenges/achievements and the weekly leaderboard.
// Kudi Points are a score only — never money, never withdrawable.
// Every outcome is decided by the server (fun.go); this page only
// renders state and animates the wheel to the server's segment.

type Quiz = {
  id: string; question: string; questionHa: string
  options: string[]; optionsHa: string[]; answered: boolean
  myChoice?: number; correct?: boolean; correctIndex?: number
  pointsEarned?: number; pctCorrect?: number; answeredCount?: number
}
type Wheel = { segments: number[]; spunToday: boolean; segment?: number; pointsEarned?: number }
type Challenge = {
  key: string; title: string; titleHa: string; hint: string; hintHa: string
  target: number; progress: number; points: number; claimed: boolean
}
type Achievement = {
  key: string; title: string; titleHa: string; hint: string; hintHa: string
  points: number; done: boolean; claimed: boolean
}
type LeaderEntry = {
  rank: number; userId: number; name: string; username: string
  avatarUrl: string; points: number; isMe: boolean
}
type FunState = {
  day: string; weekStart: string; points: number; weekPoints: number
  streak: number; bestStreak: number; checkedInToday: boolean
  quiz: Quiz; wheel: Wheel; challenges: Challenge[]; achievements: Achievement[]
  leaderboard: { entries: LeaderEntry[]; myRank: number; myPoints: number }
}

const STR = {
  en: {
    title: 'Fun & rewards', points: 'Kudi Points', thisWeek: 'this week',
    notMoney: 'Points are just for fun and bragging rights — they are not money and cannot be withdrawn or transferred.',
    streak: 'day streak', best: 'best', checkIn: 'Check in for today (+10)',
    checkedIn: 'Checked in today ✓', comeBack: 'Come back tomorrow to keep your streak alive. Every 7th day in a row earns +20 bonus.',
    quiz: 'Daily quiz', quizHint: 'One question a day. Correct = +15 points, trying = +2.',
    correct: 'Correct! 🎉', wrong: 'Not quite — the right answer is highlighted.',
    gotIt: (p: number) => `${p}% of members got this right today`,
    wheel: 'Daily Bonus Wheel', wheelHint: 'One free spin a day — you always win 5–30 points. No stakes, no losses.',
    spin: 'Spin for today’s bonus', spun: (p: number) => `You won +${p} points today ✓`,
    challenges: 'Weekly challenges', achievements: 'Achievements',
    claim: (p: number) => `Claim +${p}`, claimed: 'Claimed ✓',
    leaderboard: 'This week’s leaderboard', yourRank: (r: number, p: number) => `You are #${r} with ${p} points this week`,
    unranked: 'Earn points this week to join the leaderboard.',
    noScores: 'No points yet this week — check in and be first!',
    loadFail: 'Could not load the fun hub', retry: 'Retry',
    entryTitle: 'Daily fun is waiting 🎡', entryDone: 'Daily fun done ✓',
    entryHint: (s: number, p: number) => `${s}-day streak · ${p} Kudi Points — quiz, bonus wheel & challenges`,
    entryCta: 'Open fun hub',
  },
  ha: {
    title: 'Nishadi & lada', points: 'Kudi Points', thisWeek: 'wannan makon',
    notMoney: 'Points don nishadi ne kawai — ba kudi ba ne, ba za a iya cirewa ko turawa ba.',
    streak: 'streak na kwana', best: 'mafi kyau', checkIn: 'Shiga na yau (+10)',
    checkedIn: 'Ka shiga yau ✓', comeBack: 'Dawo gobe don ci gaba da streak. Kowace kwana ta 7 a jere tana ba da +20.',
    quiz: 'Tambayar yau', quizHint: 'Tambaya daya a rana. Daidai = +15, kokari = +2.',
    correct: 'Daidai! 🎉', wrong: 'Ba haka ba — an nuna amsa daidai.',
    gotIt: (p: number) => `${p}% na membobi sun amsa daidai yau`,
    wheel: 'Daily Bonus Wheel', wheelHint: 'Juyawa daya kyauta a rana — kana samun points 5–30 koyaushe. Babu asara.',
    spin: 'Juya don bonus na yau', spun: (p: number) => `Ka ci +${p} points yau ✓`,
    challenges: 'Kalubalen mako', achievements: 'Nasara',
    claim: (p: number) => `Karba +${p}`, claimed: 'An karba ✓',
    leaderboard: 'Jagororin wannan makon', yourRank: (r: number, p: number) => `Kai ne #${r} da points ${p} wannan makon`,
    unranked: 'Samu points wannan makon don shiga jagorori.',
    noScores: 'Babu points tukuna wannan makon — shiga ka zama na farko!',
    loadFail: 'Ba a iya loda nishadi ba', retry: 'Sake gwadawa',
    entryTitle: 'Nishadin yau yana jira 🎡', entryDone: 'An gama nishadin yau ✓',
    entryHint: (s: number, p: number) => `Streak kwana ${s} · Kudi Points ${p} — tambaya, wheel & kalubale`,
    entryCta: 'Bude nishadi',
  },
}

function useFun() {
  const [state, setState] = useState<FunState | null>(null)
  const [failed, setFailed] = useState(false)
  const load = useCallback(async () => {
    try {
      setState(await api<FunState>('/api/fun'))
      setFailed(false)
    } catch {
      setFailed(true)
    }
  }, [])
  useEffect(() => { void load() }, [load])
  return { state, failed, load }
}

const WHEEL_COLORS = ['#f59e0b', '#fbbf24', '#fb923c', '#facc15', '#f97316', '#fde68a']

function BonusWheel({ wheel, spinning, rotation }: { wheel: Wheel; spinning: boolean; rotation: number }) {
  const n = wheel.segments.length
  const gradient = wheel.segments
    .map((_, i) => `${WHEEL_COLORS[i % WHEEL_COLORS.length]} ${(i * 360) / n}deg ${((i + 1) * 360) / n}deg`)
    .join(', ')
  return (
    <div className="relative mx-auto h-52 w-52 max-w-full shrink-0" aria-hidden="true">
      <div className="absolute left-1/2 top-0 z-10 -translate-x-1/2 -translate-y-1 text-lg leading-none">▼</div>
      <div
        className="h-full w-full rounded-full border-4 border-amber-700/60 shadow-inner"
        style={{
          background: `conic-gradient(from -30deg, ${gradient})`,
          transform: `rotate(${rotation}deg)`,
          transition: spinning ? 'transform 2.4s cubic-bezier(0.12, 0.8, 0.08, 1)' : 'none',
        }}
      >
        {wheel.segments.map((pts, i) => {
          const angle = (i * 360) / n
          return (
            <span key={i} className="absolute left-1/2 top-1/2 text-sm font-extrabold text-amber-950"
              style={{ transform: `translate(-50%,-50%) rotate(${angle}deg) translateY(-78px)` }}>
              {pts}
            </span>
          )
        })}
      </div>
      <div className="absolute left-1/2 top-1/2 grid h-14 w-14 -translate-x-1/2 -translate-y-1/2 place-items-center rounded-full bg-white text-xl shadow dark:bg-slate-900">◉</div>
    </div>
  )
}

export function FunHubPage() {
  const { lang } = useI18n()
  const t = STR[lang]
  const { state, failed, load } = useFun()
  const [busy, setBusy] = useState('')
  const [rotation, setRotation] = useState(0)
  const [spinning, setSpinning] = useState(false)
  const spinTimer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(spinTimer.current), [])

  if (!state) {
    if (failed) {
      return (
        <div className={card}>
          <p className="font-bold text-slate-900 dark:text-white">{t.loadFail}</p>
          <button className={`${btn} mt-3`} onClick={() => void load()}>{t.retry}</button>
        </div>
      )
    }
    return <ViewSkeleton label="Loading…" />
  }

  const run = async (key: string, fn: () => Promise<{ pointsEarned?: number }>) => {
    if (busy) return
    setBusy(key)
    try {
      const res = await fn()
      if (res.pointsEarned) toast(`+${res.pointsEarned} ${t.points} 🎉`, 'success')
      await load()
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
      await load()
    } finally {
      setBusy('')
    }
  }

  const spin = async () => {
    if (busy || spinning || state.wheel.spunToday) return
    setBusy('wheel')
    try {
      const res = await api<{ segment: number; pointsEarned: number; alreadyDone: boolean }>(
        '/api/fun/wheel/spin', { method: 'POST' })
      const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
        || document.documentElement.classList.contains('kc-reduce-motion')
      if (reduce || res.alreadyDone) {
        toast(`+${res.pointsEarned} ${t.points} 🎉`, 'success')
        await load()
        return
      }
      // Animate to the segment the server chose (pointer at top,
      // segment centres start at 0deg and step 60deg).
      const n = state.wheel.segments.length
      const target = 360 * 5 - (res.segment * 360) / n
      setSpinning(true)
      setRotation((prev) => prev - (prev % 360) + target + 360)
      spinTimer.current = window.setTimeout(() => {
        setSpinning(false)
        toast(`+${res.pointsEarned} ${t.points} 🎉`, 'success')
        void load()
      }, 2500)
    } catch (e) {
      toast(e instanceof Error ? e.message : 'Something went wrong', 'error')
      await load()
    } finally {
      setBusy('')
    }
  }

  const quiz = state.quiz
  const options = lang === 'ha' ? quiz.optionsHa : quiz.options
  const allDailyDone = state.checkedInToday && quiz.answered && state.wheel.spunToday

  return (
    <div className="min-w-0 space-y-4">
      <div className={card}>
        <h1 className="text-2xl font-extrabold text-slate-900 dark:text-white">🎡 {t.title}</h1>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <span className="rounded-full bg-amber-100 px-4 py-2 text-base font-extrabold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
            ⭐ {state.points} {t.points}
          </span>
          <span className="rounded-full bg-slate-100 px-4 py-2 text-sm font-bold text-slate-700 dark:bg-slate-800 dark:text-slate-200">
            {state.weekPoints} {t.thisWeek}
          </span>
          <span className="rounded-full bg-orange-100 px-4 py-2 text-sm font-bold text-orange-800 dark:bg-orange-950 dark:text-orange-200">
            🔥 {state.streak} {t.streak} · {t.best} {state.bestStreak}
          </span>
        </div>
        <p className="mt-3 text-xs leading-relaxed text-slate-500 dark:text-slate-400">{t.notMoney}</p>
        {state.checkedInToday ? (
          <p className="mt-3 text-sm font-semibold text-emerald-700 dark:text-emerald-300">
            {t.checkedIn} <span className="font-normal text-slate-500 dark:text-slate-400">{t.comeBack}</span>
          </p>
        ) : (
          <button className={`${btn} mt-3 w-full sm:w-auto`} disabled={!!busy}
            onClick={() => void run('checkin', () => api('/api/fun/checkin', { method: 'POST' }))}>
            🔥 {t.checkIn}
          </button>
        )}
      </div>

      <div className={card}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">🧠 {t.quiz}</h2>
        <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">{t.quizHint}</p>
        <p className="mt-3 break-words font-bold text-slate-900 dark:text-white">
          {lang === 'ha' ? quiz.questionHa : quiz.question}
        </p>
        <div className="mt-3 grid gap-2">
          {options.map((opt, i) => {
            const isCorrect = quiz.answered && quiz.correctIndex === i
            const isMineWrong = quiz.answered && quiz.myChoice === i && !quiz.correct
            return (
              <button key={i} disabled={quiz.answered || !!busy}
                aria-pressed={quiz.answered && quiz.myChoice === i}
                className={`min-h-11 w-full touch-manipulation break-words rounded-2xl border px-4 py-2.5 text-left text-sm font-semibold transition active:scale-[0.99] disabled:opacity-100 ${
                  isCorrect
                    ? 'border-emerald-500 bg-emerald-50 text-emerald-900 dark:bg-emerald-950 dark:text-emerald-100'
                    : isMineWrong
                      ? 'border-red-400 bg-red-50 text-red-900 dark:bg-red-950 dark:text-red-100'
                      : 'border-slate-200 bg-white text-slate-800 enabled:hover:border-amber-400 enabled:hover:bg-amber-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:enabled:hover:bg-slate-700'
                }`}
                onClick={() => void run('quiz', () =>
                  api('/api/fun/quiz/answer', { method: 'POST', body: JSON.stringify({ choice: i }) }))}>
                {opt}{isCorrect ? ' ✓' : isMineWrong ? ' ✗' : ''}
              </button>
            )
          })}
        </div>
        {quiz.answered && (
          <p className="mt-3 text-sm font-semibold text-slate-700 dark:text-slate-200" role="status">
            {quiz.correct ? t.correct : t.wrong}
            {typeof quiz.pctCorrect === 'number' && (
              <span className="block text-xs font-normal text-slate-500 dark:text-slate-400">{t.gotIt(quiz.pctCorrect)}</span>
            )}
          </p>
        )}
      </div>

      <div className={card}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">🎡 {t.wheel}</h2>
        <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">{t.wheelHint}</p>
        <div className="mt-4 overflow-hidden py-2">
          <BonusWheel wheel={state.wheel} spinning={spinning} rotation={rotation} />
        </div>
        {state.wheel.spunToday && !spinning ? (
          <p className="mt-2 text-center text-sm font-semibold text-emerald-700 dark:text-emerald-300" role="status">
            {t.spun(state.wheel.pointsEarned ?? 0)}
          </p>
        ) : (
          <button className={`${btn} mt-2 w-full`} disabled={!!busy || spinning} onClick={() => void spin()}>
            {t.spin}
          </button>
        )}
      </div>

      <div className={card}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">🏆 {t.challenges}</h2>
        <ul className="mt-3 space-y-3">
          {state.challenges.map((c) => (
            <li key={c.key} className="flex min-w-0 flex-wrap items-center gap-3">
              <div className="min-w-0 flex-1 basis-48">
                <p className="break-words text-sm font-bold text-slate-900 dark:text-white">{lang === 'ha' ? c.titleHa : c.title}</p>
                <p className="break-words text-xs text-slate-500 dark:text-slate-400">{lang === 'ha' ? c.hintHa : c.hint} · {c.progress}/{c.target}</p>
                <div className="mt-1.5 h-2 overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800" role="progressbar"
                  aria-valuenow={c.progress} aria-valuemin={0} aria-valuemax={c.target}>
                  <div className="h-full rounded-full bg-amber-500 transition-all"
                    style={{ width: `${Math.min(100, (c.progress / c.target) * 100)}%` }} />
                </div>
              </div>
              {c.claimed ? (
                <span className={`${chip} shrink-0`} aria-disabled="true">{t.claimed}</span>
              ) : (
                <button className={`${c.progress >= c.target ? btn : btnGhost} shrink-0`}
                  disabled={!!busy || c.progress < c.target}
                  onClick={() => void run(`ch-${c.key}`, () =>
                    api(`/api/fun/challenges/${c.key}/claim`, { method: 'POST' }))}>
                  {t.claim(c.points)}
                </button>
              )}
            </li>
          ))}
        </ul>
      </div>

      <div className={card}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">🏅 {t.achievements}</h2>
        <ul className="mt-3 space-y-3">
          {state.achievements.map((a) => (
            <li key={a.key} className="flex min-w-0 flex-wrap items-center gap-3">
              <div className="min-w-0 flex-1 basis-48">
                <p className="break-words text-sm font-bold text-slate-900 dark:text-white">
                  {a.claimed ? '✅ ' : a.done ? '⭐ ' : '🔒 '}{lang === 'ha' ? a.titleHa : a.title}
                </p>
                <p className="break-words text-xs text-slate-500 dark:text-slate-400">{lang === 'ha' ? a.hintHa : a.hint}</p>
              </div>
              {a.claimed ? (
                <span className={`${chip} shrink-0`} aria-disabled="true">{t.claimed}</span>
              ) : (
                <button className={`${a.done ? btn : btnGhost} shrink-0`} disabled={!!busy || !a.done}
                  onClick={() => void run(`ach-${a.key}`, () =>
                    api(`/api/fun/achievements/${a.key}/claim`, { method: 'POST' }))}>
                  {t.claim(a.points)}
                </button>
              )}
            </li>
          ))}
        </ul>
      </div>

      <div className={card}>
        <h2 className="text-lg font-extrabold text-slate-900 dark:text-white">👑 {t.leaderboard}</h2>
        {state.leaderboard.entries.length === 0 ? (
          <p className="mt-2 text-sm text-slate-500 dark:text-slate-400">{t.noScores}</p>
        ) : (
          <ol className="mt-3 space-y-1">
            {state.leaderboard.entries.map((e) => (
              <li key={e.userId}
                className={`flex min-h-11 items-center gap-3 rounded-2xl px-3 py-1.5 ${e.isMe ? 'bg-amber-50 ring-1 ring-amber-200 dark:bg-amber-950 dark:ring-amber-900' : ''}`}>
                <span className="w-8 shrink-0 text-center font-extrabold text-slate-500 dark:text-slate-400">
                  {e.rank === 1 ? '🥇' : e.rank === 2 ? '🥈' : e.rank === 3 ? '🥉' : `#${e.rank}`}
                </span>
                <button type="button" onClick={() => openProfile(e.userId, e.username)}
                  className="flex min-h-11 min-w-0 flex-1 touch-manipulation items-center gap-2.5 text-left">
                  {e.avatarUrl ? (
                    <img src={e.avatarUrl} alt="" width={36} height={36} loading="lazy"
                      className="h-9 w-9 shrink-0 rounded-full object-cover" />
                  ) : (
                    <span aria-hidden="true" className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-amber-100 font-bold text-amber-800 dark:bg-amber-950 dark:text-amber-200">
                      {e.name.slice(0, 1).toUpperCase()}
                    </span>
                  )}
                  <span className="min-w-0">
                    <span className="block truncate text-sm font-bold text-slate-900 dark:text-white">{e.name}</span>
                    <span className="block truncate text-xs text-slate-500 dark:text-slate-400">@{e.username}</span>
                  </span>
                </button>
                <span className="shrink-0 font-extrabold text-amber-700 dark:text-amber-300">{e.points}</span>
              </li>
            ))}
          </ol>
        )}
        <p className="mt-3 text-sm font-semibold text-slate-600 dark:text-slate-300" role="status">
          {state.leaderboard.myRank > 0
            ? t.yourRank(state.leaderboard.myRank, state.leaderboard.myPoints)
            : t.unranked}
          {allDailyDone ? ' ✓' : ''}
        </p>
      </div>
    </div>
  )
}

/** Compact feed entry card: today's streak/points + tap into the hub.
 *  Hides itself if the hub state cannot load (never blocks the feed). */
export function FunEntryCard() {
  const { lang } = useI18n()
  const t = STR[lang]
  const { state, failed } = useFun()
  if (failed || !state) return null
  const done = state.checkedInToday && state.quiz.answered && state.wheel.spunToday
  return (
    <button type="button" onClick={() => navigateTo({ kind: 'more', tab: 'fun' })}
      aria-label={t.entryCta}
      className="mb-4 flex min-h-11 w-full min-w-0 touch-manipulation items-center gap-3 rounded-3xl border border-amber-200 bg-gradient-to-r from-amber-50 to-orange-50 p-4 text-left transition active:scale-[0.99] hover:border-amber-300 dark:border-amber-900 dark:from-amber-950 dark:to-orange-950">
      <span aria-hidden="true" className="grid h-11 w-11 shrink-0 place-items-center rounded-full bg-amber-500 text-xl text-white">🎡</span>
      <span className="min-w-0 flex-1">
        <span className="block break-words font-extrabold text-slate-900 dark:text-white">
          {done ? t.entryDone : t.entryTitle}
        </span>
        <span className="block break-words text-sm text-slate-600 dark:text-slate-300">
          {t.entryHint(state.streak, state.points)}
        </span>
      </span>
      <span aria-hidden="true" className="shrink-0 font-bold text-amber-700 dark:text-amber-300">›</span>
    </button>
  )
}
