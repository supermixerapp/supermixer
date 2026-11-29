/*
 * A project's database password: the postgres login's, which users connect
 * with. Chosen on New project (or generated), seen and reset in
 * Database › Settings and the Connect sheet.
 */
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useCallback, useEffect, useRef, useState } from 'react'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { PermissionButton } from '@/components/permission-button'
import { stackQuery, useKeyRotationDone } from '@/components/project/stack'
import { Alert } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { CopyField } from '@/components/ui/copy'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toaster'
import { api, unwrap, type Schemas } from '@/lib/api/client'
import { can } from '@/lib/api/hooks'
import { t, Trans } from '@/lib/i18n'

// As the backend checks them (provision.ValidDatabasePassword).
const MIN = 12
const MAX = 128

/** What's wrong with a database password, or null. Empty is fine: Supermixer makes one. */
export function databasePasswordProblem(pw: string): string | null {
  if (!pw) return null
  if (!/^[\x20-\x7e]*$/.test(pw)) return t('project:databasePassword.onlyKeyboardCharacters')
  if (pw.length < MIN) return t('project:databasePassword.atLeastCharacters', { min: MIN })
  if (pw.length > MAX) return t('project:databasePassword.atMostCharacters', { max: MAX })
  return null
}

/** Letters and digits only, so it needs no escaping in a connection string: about 143 bits. */
export function generateDatabasePassword(length = 24): string {
  const chars = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'
  const out: string[] = []
  const buf = new Uint8Array(64)
  while (out.length < length) {
    crypto.getRandomValues(buf)
    for (const b of buf) {
      // 248 = 4 × 62: no bias.
      if (b < 248 && out.length < length) out.push(chars[b % 62]!)
    }
  }
  return out.join('')
}

function strong(pw: string): boolean {
  const kinds = [/[a-z]/, /[A-Z]/, /[0-9]/, /[^A-Za-z0-9]/].filter((r) => r.test(pw)).length
  return pw.length >= 20 || (pw.length >= 16 && kinds >= 3)
}

/** The password field: typed or generated, with a plain-language check. */
export function DatabasePasswordField({
  id,
  value,
  onChange,
  emptyHint,
  autoFocus,
}: {
  id: string
  value: string
  onChange: (value: string) => void
  emptyHint: string
  autoFocus?: boolean
}) {
  const [shown, setShown] = useState(false)
  const problem = databasePasswordProblem(value)
  const hint = !value
    ? emptyHint
    : problem ?? (strong(value) ? t('project:databasePassword.strongPassword') : t('project:databasePassword.couldBeStronger'))
  return (
    <FormField label={t('project:databasePassword.databasePassword')} htmlFor={id} description={hint}>
      <div className="flex gap-2">
        <Input
          id={id}
          type={shown ? 'text' : 'password'}
          autoComplete="new-password"
          spellCheck={false}
          autoFocus={autoFocus}
          maxLength={MAX}
          aria-invalid={!!problem}
          className="font-mono"
          value={value}
          onChange={(e) => onChange(e.target.value)}
        />
        <Button type="button" variant="default" onClick={() => setShown((s) => !s)} disabled={!value}>
          {shown ? t('project:databasePassword.hide') : t('project:databasePassword.show')}
        </Button>
        <Button
          type="button"
          variant="default"
          onClick={() => {
            onChange(generateDatabasePassword())
            setShown(true)
          }}
        >
          {t('project:databasePassword.generate')}
        </Button>
      </div>
    </FormField>
  )
}

/** The password, revealed on request (audited), for those who can see secrets. */
export function RevealDatabasePassword({ project }: { project: Schemas['Project'] }) {
  const reveal = useRevealDatabasePassword(project.ref)
  if (reveal.data) return <CopyField value={reveal.data.password} />
  return (
    <span className="flex items-center gap-3">
      <span className="font-mono text-xs text-foreground-lighter">••••••••••••</span>
      <PermissionButton
        allowed={can(project, 'project:secrets:read')}
        action={t('project:databasePassword.seeThisProjectSDatabasePassword')}
        variant="default"
        size="tiny"
        loading={reveal.isPending}
        onClick={() => reveal.mutate()}
      >
        {t('project:databasePassword.reveal')}
      </PermissionButton>
      {reveal.error && <span className="text-xs text-destructive">{reveal.error.message}</span>}
    </span>
  )
}

function useRevealDatabasePassword(ref: string) {
  return useMutation({
    mutationKey: ['projects', ref, 'database-password'],
    mutationFn: () => unwrap(api.POST('/projects/{ref}/database-password', { params: { path: { ref } } })),
  })
}

/** Database › Settings: reveal, and (created stacks) reset. */
export function DatabasePasswordRow({ project }: { project: Schemas['Project'] }) {
  const ref = project.ref
  const queryClient = useQueryClient()
  const managed = !!project.stack
  const stack = useQuery({ ...stackQuery(ref), enabled: managed })
  const [open, setOpen] = useState(false)
  const [password, setPassword] = useState('')
  // A revealed password is out of date once a change finishes: show the button again.
  const [revision, setRevision] = useState(0)
  // The stack's last error is shown here only after a change started here:
  // otherwise it's about something else (a backup, an upgrade).
  const [startedHere, setStartedHere] = useState(false)
  const changed = useCallback(() => {
    setRevision((r) => r + 1)
    // A reset answers part of the advice to rotate keys.
    void queryClient.invalidateQueries({ queryKey: ['projects', ref, 'rotation-advisories'] })
  }, [queryClient, ref])
  // One started here (it can finish before the next poll on a paused stack).
  const changeStarted = useKeyRotationDone(ref, changed, managed)
  // One started elsewhere, seen running.
  const changing = stack.data?.operation === 'changing_database_password'
  const wasChanging = useRef(changing)
  useEffect(() => {
    if (wasChanging.current && !changing) changed()
    wasChanging.current = changing
  }, [changing, changed])

  const reset = useMutation({
    mutationFn: (pw: string) =>
      unwrap(
        api.PUT('/projects/{ref}/database-password', {
          params: { path: { ref } },
          body: pw ? { password: pw } : {},
        })
      ),
    onSuccess: async () => {
      toast.success(t('project:databasePassword.changingTheDatabasePassword'))
      setOpen(false)
      setPassword('')
      setStartedHere(true)
      setRevision((r) => r + 1)
      await changeStarted()
    },
    onError: (e) => toast.error(e.message),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: ['projects', ref, 'stack'] }),
  })

  const s = stack.data
  const notReady = !s
    ? t('project:databasePassword.loading')
    : s.operation
      ? t('project:databasePassword.theStackIsBusyWaitFor')
      : s.status !== 'running' && s.status !== 'paused'
        ? t('project:databasePassword.startTheStackFirst')
        : null

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <RevealDatabasePassword key={revision} project={project} />
        {managed && (
          <span className="flex items-center gap-3">
            {changing && <span className="text-xs text-foreground-lighter">{t('project:databasePassword.changing')}</span>}
            <PermissionButton
              allowed={can(project, 'project:update')}
              action={t('project:databasePassword.changeThisProjectSDatabasePassword')}
              variant="default"
              size="tiny"
              disabled={!!notReady}
              title={notReady ?? undefined}
              onClick={() => setOpen(true)}
            >
              {t('project:databasePassword.resetPassword')}
            </PermissionButton>
          </span>
        )}
      </div>
      {!managed && (
        <p className="text-xs text-foreground-lighter">
          <Trans
            i18nKey="project:databasePassword.connectedStackHint"
            components={{ a: <Link to="/project/$ref/settings/general" params={{ ref }} className="text-foreground underline underline-offset-2" /> }}
          />
        </p>
      )}
      {managed && startedHere && s?.error && !s.operation && <Alert variant="warning" title={s.error.split('\n')[0]!} />}
      <ConfirmDialog
        open={open}
        onOpenChange={(o) => {
          setOpen(o)
          if (!o) setPassword('')
        }}
        variant="warning"
        title={t('project:databasePassword.resetTheDatabasePassword')}
        description={t('project:databasePassword.resetDescription', { user: project.database.user })}
        confirmLabel={t('project:databasePassword.resetPassword')}
        disabled={!!databasePasswordProblem(password)}
        loading={reset.isPending}
        onConfirm={() => reset.mutate(password)}
      >
        <DatabasePasswordField
          id="new-database-password"
          value={password}
          onChange={setPassword}
          emptyHint={t('project:databasePassword.leaveItEmptyAndSupermixerMakes')}
          autoFocus
        />
      </ConfirmDialog>
    </div>
  )
}
