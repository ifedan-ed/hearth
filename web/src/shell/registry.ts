// The module registry as the screens reach it: the Shell provides the one
// Registry (modules/index.ts) through React context, so a screen asks
// useRegistry() instead of importing the module list (which would import
// every registration back into each screen).
import { createContext, useContext } from 'react'
import { Registry } from './modules'

export const RegistryContext = createContext<Registry>(new Registry([]))

export function useRegistry(): Registry {
  return useContext(RegistryContext)
}
