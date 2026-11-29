/*
 * Where Supermixer's source is: it's open source and meant to be run on
 * people's own servers, so the homepage and the sign-in pages point there.
 */
import { GitHubMark } from '@/components/provider-icon'
import { Button } from '@/components/ui/button'
import { t } from '@/lib/i18n'

export const GITHUB_URL = 'https://github.com/supermixerapp/supermixer'

/** The GitHub mark as a top-bar button, sized like the language menu's. */
export function GitHubIconLink() {
  return (
    <Button
      asChild
      variant="text"
      rounded
      className="h-[26px] w-[26px] px-0"
      aria-label={t('common:github.supermixerOnGitHub')}
      title={t('common:github.supermixerOnGitHub')}
    >
      <a href={GITHUB_URL} target="_blank" rel="noopener noreferrer">
        <GitHubMark size={16} />
      </a>
    </Button>
  )
}

/** "Get it on GitHub", as a button. */
export function GetItOnGitHub({ size = 'medium' }: { size?: 'tiny' | 'small' | 'medium' }) {
  return (
    <Button asChild size={size} variant="default" icon={<GitHubMark size={16} />}>
      <a href={GITHUB_URL} target="_blank" rel="noopener noreferrer">
        {t('common:github.getItOnGitHub')}
      </a>
    </Button>
  )
}
