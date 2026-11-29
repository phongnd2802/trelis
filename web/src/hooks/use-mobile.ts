import * as React from "react"

const MOBILE_BREAKPOINT = 768

function isMobileViewport() {
  return (
    window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`).matches ||
    window.innerWidth < MOBILE_BREAKPOINT
  )
}

/** useIsMobile reports whether the viewport is at phone width. */
export function useIsMobile() {
  const [isMobile, setIsMobile] = React.useState(isMobileViewport)

  React.useEffect(() => {
    const mql = window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`)
    const onChange = () => {
      setIsMobile(mql.matches || window.innerWidth < MOBILE_BREAKPOINT)
    }
    mql.addEventListener("change", onChange)
    setIsMobile(mql.matches || window.innerWidth < MOBILE_BREAKPOINT)
    return () => mql.removeEventListener("change", onChange)
  }, [])

  return isMobile
}
