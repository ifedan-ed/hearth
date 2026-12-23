import { useEffect } from 'react'
import { ApiError } from '../api/client'

// useRetryOnline tries again when the network is back what failed for want
// of it (an answer of the server's, an ApiError, stands).
export function useRetryOnline(error: unknown, retry: () => unknown) {
  useEffect(() => {
    if (!error || error instanceof ApiError) return
    addEventListener('online', retry)
    return () => removeEventListener('online', retry)
  }, [error, retry])
}
