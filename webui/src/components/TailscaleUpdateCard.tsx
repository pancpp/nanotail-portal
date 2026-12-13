import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, CheckCircle2, LoaderCircle, RefreshCw, ShieldAlert, Sparkles } from 'lucide-react'
import Button from './Button'
import { useAuth } from '../auth'
import { useI18n } from '../i18n'
import { useTailscaleUpdate } from '../useTailscaleUpdate'

export default function TailscaleUpdateCard() {
  const { t, locale } = useI18n()
  const { accessToken, logout } = useAuth()
  const { update, busy, error, connectionLost, watching, watchExpired, reload, check, start } = useTailscaleUpdate(accessToken, logout)
  const [confirming, setConfirming] = useState<string | null>(null)
  const updating = update?.state === 'UPDATING' || watching
  const disabledReason = busy ? t('Wait for the current request to finish.') : updating ? t('Wait for the Tailscale update to finish.') : ''
  const formatDate = (value: string) => new Date(value).toLocaleString(locale)
  const target = update?.targetVersion ?? ''
  const updated = update?.state === 'SUCCEEDED' && update.currentVersion === update.targetVersion

  return <section className="panel tailscale-update" aria-labelledby="tailscale-update-heading">
    <div className="panel__header">
      <div><span className="panel__eyebrow">TAILSCALE</span><h2 id="tailscale-update-heading">{t('Tailscale client')}</h2></div>
      <Sparkles size={22} aria-hidden="true" />
    </div>
    <div className="credential-form upgrade-content" aria-busy={!!busy}>
      <p className="credential-intro">{t('Check Tailscale’s package repository for a newer client. Updating restarts Tailscale on this device.')}</p>
      {update && <p className="upgrade-current">{t('Installed version')} <strong>{update.currentVersion}</strong></p>}
      {update && <p className="password-help">{t(update.autoUpdate ? 'Tailscale’s automatic updates are on for this device.' : 'Tailscale’s automatic updates are off for this device.')}</p>}
      {update && update.state !== 'IDLE' && <div className={`upgrade-installation${update.state === 'FAILED' ? ' upgrade-installation--error' : ''}`}
        role={update.state === 'FAILED' ? 'alert' : 'status'} aria-live="polite">
        {update.state === 'UPDATING' && <>
          <h3><LoaderCircle size={20} className="spin" aria-hidden="true" />{t('Updating Tailscale to {version}…', { version: target })}</h3>
          <p>{t('Tailscale restarts during the update. Devices using this exit node lose their connection briefly.')}</p>
          {connectionLost && <p className="password-help">{t('Waiting for the portal to reconnect…')}</p>}
          {watchExpired && <p>{t('The update is taking longer than expected. Reload the Tailscale version before trying again.')}</p>}
        </>}
        {update.state === 'SUCCEEDED' && <>
          <h3><CheckCircle2 size={20} aria-hidden="true" />{updated ? t('Tailscale updated to {version}', { version: target }) : t('Tailscale update finished')}</h3>
          {update.finishedAt && <p className="password-help">{t('Finished {time}', { time: formatDate(update.finishedAt) })}</p>}
        </>}
        {update.state === 'FAILED' && <>
          <h3><AlertTriangle size={20} aria-hidden="true" />{target ? t('The update to {version} failed', { version: target }) : t('The Tailscale update failed')}</h3>
          <p>{t('Tailscale was not updated, or the update did not finish. Check the device’s update log, then try again.')}</p>
          <p className="password-help"><code>journalctl -u nanotail-tailscale-update</code></p>
        </>}
        {(watchExpired || update.state === 'FAILED') && <Button type="button" className="text-action" disabledReason={busy ? t('Wait for the current request to finish.') : ''} onClick={() => { void reload() }}>{t('Reload Tailscale version')}</Button>}
      </div>}
      <div className="upgrade-online">
        <h3>{t('Online updates')}</h3>
        {update?.checkedAt && <p className="password-help">{t('Last checked: {time}', { time: formatDate(update.checkedAt) })}</p>}
        {update?.latestVersion && update.updateAvailable && <div className="upgrade-release">
          <p className="upgrade-release__version">{t('Version {version} is available', { version: update.latestVersion })}</p>
          {update.urgentSecurityUpdate && <p className="tailscale-update__urgent"><ShieldAlert size={17} aria-hidden="true" />{t('Tailscale marks this as an urgent security update.')}</p>}
          <Button type="button" className="secondary-button" disabledReason={disabledReason} onClick={() => setConfirming(update.latestVersion)}>
            {busy === 'updating' ? <LoaderCircle size={17} className="spin" aria-hidden="true" /> : <RefreshCw size={17} aria-hidden="true" />}{t('Update Tailscale')}
          </Button>
        </div>}
        {update?.checkedAt && !update.updateAvailable && <p role="status">{t('Tailscale is up to date.')}</p>}
        <Button type="button" className="secondary-button" disabledReason={disabledReason} onClick={() => { void check() }}>
          {busy === 'checking' ? <LoaderCircle size={17} className="spin" aria-hidden="true" /> : <RefreshCw size={17} aria-hidden="true" />}{t('Check for Tailscale updates')}
        </Button>
      </div>
      {busy && <p className="upgrade-progress" role="status">{busy === 'loading' ? t('Loading the Tailscale version…') : busy === 'checking' ? t('Checking for Tailscale updates…') : t('Starting the Tailscale update…')}</p>}
      {error && <div className="upgrade-error">
        <p className="form-error" role="alert">{t(error)}</p>
        <Button type="button" className="text-action" disabledReason={busy ? t('Wait for the current request to finish.') : ''} onClick={() => { void reload() }}>{t('Reload Tailscale version')}</Button>
      </div>}
    </div>
    {confirming && <UpdateTailscaleDialog version={confirming} disabledReason={disabledReason}
      onClose={() => setConfirming(null)} onUpdate={() => { const version = confirming; setConfirming(null); void start(version) }} />}
  </section>
}

function UpdateTailscaleDialog({ version, disabledReason, onClose, onUpdate }: {
  version: string
  disabledReason: string
  onClose: () => void
  onUpdate: () => void
}) {
  const { t } = useI18n()
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const element = dialog.current!
    const previousFocus = document.activeElement as HTMLElement | null
    const previousOverflow = document.body.style.overflow
    element.showModal()
    document.body.style.overflow = 'hidden'
    return () => { element.close(); document.body.style.overflow = previousOverflow; previousFocus?.focus() }
  }, [])
  return <dialog ref={dialog} className="setup-dialog upgrade-install-dialog" aria-labelledby="tailscale-update-title" aria-describedby="tailscale-update-description" onCancel={event => { event.preventDefault(); onClose() }}>
    <div className="panel__header"><h2 id="tailscale-update-title">{t('Update Tailscale to {version}?', { version })}</h2></div>
    <p id="tailscale-update-description" className="setup-dialog__description">{t('Tailscale restarts during the update. Its tailnet connections, including devices using this exit node and this page if you opened it over Tailscale, are interrupted briefly.')}</p>
    <div className="setup-dialog__footer upgrade-install-actions">
      <Button type="button" className="secondary-button" autoFocus onClick={onClose}>{t('Cancel')}</Button>
      <Button type="button" className="secondary-button" disabledReason={disabledReason} onClick={onUpdate}><RefreshCw size={17} aria-hidden="true" />{t('Update Tailscale')}</Button>
    </div>
  </dialog>
}
