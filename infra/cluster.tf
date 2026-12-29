resource "kind_cluster" "this" {
  name            = var.cluster_name
  node_image      = var.node_image
  kubeconfig_path = var.kubeconfig_path
  wait_for_ready  = true

  kind_config {
    kind        = "Cluster"
    api_version = "kind.x-k8s.io/v1alpha4"

    # One node is enough: every pod of the runner works alone.
    node {
      role = "control-plane"

      # A pod cannot ask for a limit of processes itself. It is a setting of the node.
      kubeadm_config_patches = [
        yamlencode({
          apiVersion   = "kubelet.config.k8s.io/v1beta1"
          kind         = "KubeletConfiguration"
          podPidsLimit = var.max_processes
        })
      ]
    }
  }
}
