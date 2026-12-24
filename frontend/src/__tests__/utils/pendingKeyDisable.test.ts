import { rememberPendingKeyDisable, takePendingKeyDisable } from '../../utils/pendingKeyDisable'

describe('pending API key disable', () => {
  beforeEach(() => sessionStorage.clear())

  it('remembers a disable link interrupted by sign-in and hands it back once', () => {
    rememberPendingKeyDisable({ pathname: '/settings/api-keys', search: { disable: 'k1' } })
    expect(takePendingKeyDisable()).toBe('k1')
    expect(takePendingKeyDisable()).toBeNull()
  })

  it('ignores other pages and plain visits to the API keys page', () => {
    rememberPendingKeyDisable({ pathname: '/client', search: { disable: 'k1' } })
    rememberPendingKeyDisable({ pathname: '/settings/api-keys', search: {} })
    rememberPendingKeyDisable(undefined)
    expect(takePendingKeyDisable()).toBeNull()
  })
})
