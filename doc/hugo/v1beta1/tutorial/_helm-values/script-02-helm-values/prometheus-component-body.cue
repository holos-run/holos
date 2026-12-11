package holos

// Produce a TaskSet that renders a Helm chart.
holos: Helm.TaskSet

Helm: #Helm & {
	Chart: {
		name:    "prometheus"
		version: "25.27.0"
		repository: {
			name: "prometheus-community"
			url:  "https://prometheus-community.github.io/helm-charts"
		}
	}
}
