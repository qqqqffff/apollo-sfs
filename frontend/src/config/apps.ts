// Sub-applications that share Apollo SFS accounts and appear in the navbar's
// "Apps" dropdown. To add one, append an entry — nothing else needs to change.
// See docs/app_design_guidelines.md for what a sub-app must look like.
export interface SubApp {
  id: string
  name: string
  description: string
  url: string
  // Audience name for the sign-in handoff (POST /auth/handoff). When set, this
  // app's host is the only one /login?return= will send a signed-in user back
  // to — see utils/handoff.ts and docs/auth_handoff.md.
  handoffAudience?: string
}

export const SUB_APPS: SubApp[] = [
  {
    id: 'budjit',
    name: 'Budj.It',
    description: 'Finance tracker & goals',
    url: 'https://budjit.apollo-sfs.com',
    handoffAudience: 'budjit',
  },
]
