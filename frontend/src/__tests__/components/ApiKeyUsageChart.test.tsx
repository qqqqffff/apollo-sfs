import { render, screen, fireEvent } from '@testing-library/react'
import '@testing-library/jest-dom'
import { ApiKeyUsageChart } from '../../components/ApiKeyUsageChart'

const points = [
  { t: '2026-12-01T10:00:00Z', reads: 3, writes: 1, deletes: 0, throttled: 0 },
  { t: '2026-12-01T10:01:00Z', reads: 5, writes: 0, deletes: 2, throttled: 4 },
]

describe('ApiKeyUsageChart', () => {
  it('draws one line per series and names each with its total', () => {
    const { container } = render(<ApiKeyUsageChart points={points} stepSeconds={60} />)
    expect(container.querySelectorAll('polyline')).toHaveLength(3)
    const legend = screen.getByRole('list', { name: 'Legend' })
    expect(legend).toHaveTextContent('Reads 8')
    expect(legend).toHaveTextContent('Writes 1')
    expect(legend).toHaveTextContent('Deletes 2')
  })

  it('offers a table view with every bucket', () => {
    render(<ApiKeyUsageChart points={points} stepSeconds={60} />)
    fireEvent.click(screen.getByRole('button', { name: 'Show table' }))
    expect(screen.getAllByRole('row')).toHaveLength(3) // header + 2 buckets
    expect(screen.getByRole('columnheader', { name: 'Throttled' })).toBeInTheDocument()
  })

  it('says so when the range has no requests', () => {
    render(<ApiKeyUsageChart points={[{ ...points[0], reads: 0, writes: 0 }]} stepSeconds={60} />)
    expect(screen.getByText('No requests in this range')).toBeInTheDocument()
  })
})
