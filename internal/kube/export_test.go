package kube

// InClusterFrom is inCluster, for the external tests (kube_test), which
// use the stand-in API of kubetest (which imports this package).
var InClusterFrom = inCluster
