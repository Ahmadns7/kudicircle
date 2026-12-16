import { useEffect, useState } from 'react'
import { api, card } from './ui'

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
          payment is held in escrow until the work is delivered (currently test mode).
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
  useEffect(() => { document.title = 'Page not found · KudiCircle' }, [])
  return (
    <main className="grid min-h-dvh place-items-center bg-slate-50 px-4 py-8 text-center text-slate-700 dark:bg-slate-950 dark:text-slate-300">
      <div className="w-full max-w-md">
        <p aria-hidden="true" className="text-5xl">◉</p>
        <h1 className="mt-4 text-3xl font-extrabold text-slate-900 dark:text-white">404 — page not found</h1>
        <p className="mt-2 text-sm leading-relaxed text-slate-500 dark:text-slate-400">
          This page does not exist on KudiCircle. The link may be old or mistyped.
        </p>
        <div className="mt-6 flex flex-wrap justify-center gap-2">
          <button onClick={onHome} className="min-h-11 rounded-full bg-amber-700 px-5 py-2.5 font-bold text-white transition hover:bg-amber-600 active:scale-[0.98]">KudiCircle home</button>
          <button onClick={onJobs} className="min-h-11 rounded-full border border-slate-300 px-5 py-2.5 font-bold text-slate-800 transition hover:bg-slate-100 active:scale-[0.98] dark:border-slate-700 dark:text-white dark:hover:bg-slate-800">Browse open jobs</button>
          <a href="/verify" className="inline-flex min-h-11 items-center rounded-full border border-slate-300 px-5 py-2.5 font-bold text-slate-800 transition hover:bg-slate-100 active:scale-[0.98] dark:border-slate-700 dark:text-white dark:hover:bg-slate-800">Verify a transaction</a>
        </div>
      </div>
    </main>
  )
}
